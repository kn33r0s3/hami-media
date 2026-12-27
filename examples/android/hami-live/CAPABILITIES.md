# What Hami Live can do

State: 26 December 2026, version 1.0.0-rc.1. This is the only list that says what is ready. A feature is not
ready because its button exists.

| State | Meaning |
|---|---|
| **READY** | Works, and automatic tests cover it, with real media where media matters |
| **READY WITH LIMITATIONS** | Works as described; the row names what is missing |
| **UNVERIFIED** | Built, but nobody has seen it work under real conditions |
| **BLOCKED** | Cannot be tested here; the row says what is needed |
| **FUTURE** | Not built; the second part says where it belongs |
| **NOT SUPPORTED** | Not built, and not planned for this version |

**Tested on:** Chromium 1248 on one Mac, and the Android 15 emulator with WebView 124. All media ran on this
one computer, with a simulated camera. **Not tested:** real phones, Safari, Firefox, real networks, a public
server, Linux, more than a few video viewers.

**How to read "Tests":** *server* = `demo-server/server.test.mjs`, *page* = `web/test/`, *journey* =
`test/e2e.test.mjs` with a real browser and the real media server, *emulator* = by hand and by script on
26 December 2026, not repeated automatically.

## Today

### Accounts and access

| Feature | State | How it works | Tests | Limits, and the next step |
|---|---|---|---|---|
| Watch and chat as a guest | READY | A guest identity in a cookie, forgotten two days after the last visit | server, journey | A removed guest can come back as a new guest. The host can close the chat for guests |
| Create an account, sign in, sign out | READY | User name and password (scrypt); 30 days signed in; sign-out ends a broadcast of that session | server, journey | No e-mail, so no "forgot password". The operator can set a new one. Next: an e-mail service, then verified addresses and recovery |
| Change the password, sign out everywhere, delete the account | READY | Other sessions end at once, also their video | server | – |
| Two-factor sign-in, sign-in with other services | NOT SUPPORTED | – | – | The account table and the session cookie stay the same if it is added |
| Rules for guests, accounts, co-hosts, owners, administrators | READY | Checked on the server for every request, also for media requests; a media token works only with its owner's session. Who is connected is kept in the database, so a removal also works after a restart | server | – |
| Separate super-administrator role and privileged-action step-up | FUTURE | The application currently has an administrator flag assigned by a server operator | – | A separate super-administrator role, step-up and MFA are not implemented |
| Protection against guessing and floods | READY WITH LIMITATIONS | Limits per person and per address; one IPv6 network counts as one address | server | Kept in memory of one server. No protection against a large attack from many addresses |

### Finding and watching

| Feature | State | How it works | Tests | Limits, and the next step |
|---|---|---|---|---|
| List of live broadcasts, search, categories | READY | Live means that the media server sees a publisher with a track. Nothing is invented | server, journey | At most 100 at once; search finds the rest |
| Number of viewers | READY | Different people with an open page, without the hosts | server, journey | People, not proven eyes; somebody who vanishes is counted for up to 75 seconds |
| Independent audiences and viewing permissions for each host in one room | READY WITH LIMITATIONS | Each publisher can allow room viewers or named accounts. Hami Live signs only permitted publisher IDs, checks current policy on proxied subscriptions, and removes revoked streams; Hami-media rejects out-of-scope tracks before allocating a viewer peer. Room-wide access remains the compatible default | server, Go, browser viewer unit tests, real local multi-account E2E | Revocation closes and rebuilds an affected multi-stream viewer connection with its remaining allowed streams. Up to 10 stage publishers. Public networking, separate-network recovery, and 19,000-participant capacity are unverified |
| Picture and sound | READY | `hami-media-client`; "playing" needs new pictures in the last two seconds | page, journey, emulator | H.264 and VP8. Capacity is not measured |
| Coming back after a break | READY WITH LIMITATIONS | Viewer, chat and studio recover independently, also after a restart of either server | page, journey | On one computer only. Change between Wi-Fi and mobile data: BLOCKED, needs a phone |
| "Ended", "host is away", "network blocks video", "full" | READY | Each has its own text | page, journey | A blocked network is tested with a simulated failure |
| Sound only | READY | Subscribes to no video | page, journey | – |
| Choosing a picture size | NOT SUPPORTED | The media server picks the size that fits, if the host sends several | – | The SDK has `switchLayer()`; it reconnects, so it is not offered |
| Watching in the background | READY WITH LIMITATIONS | A browser tab plays on. The Android app stops after 10 seconds and starts again on return | emulator | Next: a player service for Android |
| Private rooms with an invitation link | READY | Others get the same answer as for a room that does not exist | server, journey | – |

### Going live

| Feature | State | How it works | Tests | Limits, and the next step |
|---|---|---|---|---|
| Preview, camera and microphone, on and off | READY | Off releases the device; viewers see a card with the name | page, journey, emulator | Real cameras: UNVERIFIED |
| Studio color looks and DeepAR effects | READY WITH LIMITATIONS | Eight browser canvas looks (`natural`, `warm`, `cool`, `vivid`, `soft`, `mono`, `sepia`, `vintage`) and no-filter mode publish their processed video track; DeepAR Aviators is the only catalog entry with a sample URL and loads on demand with a user-supplied, non-saved Web license. All 16 catalog entries lacking supplied assets are visible as unavailable | page (`effects.test.mjs`, `publisher.test.mjs`), CSP parity (`check-frontend.mjs`), local processed-video E2E | The E2E confirms a canvas track reaches a viewer through the local SFU with microphone audio; licensed DeepAR Web key and additional `.deepar` effect assets are external, and licensed DeepAR remains unverified |
| Switch the camera | UNVERIFIED | Closes one, opens the other | – | The emulator's page saw one camera. Needs a phone |
| Refused permission | READY | The page says what to do; the app opens Android's settings | page, journey, emulator | – |
| Three picture sizes at once | UNVERIFIED | Simulcast of the SDK, off by default, offered only where the browser has the right H.264 | engine tests only | Costs the creator more upload and CPU |
| No picture while nobody watches | READY | SDK option `pauseUnwatched`, on by default here; sound continues | engine measurements, journey | – |
| Up to ten people on stage | READY WITH LIMITATIONS | Ask, accept, take back; hosts see and hear each other. A speaker control restores sound if autoplay is blocked. From three hosts on, every picture gets smaller | server, page, journey with two hosts | Five hosts with real video worked once, by script (1.2 Mbit/s for the viewer). Six to ten are not tested |
| Background, lock, rotation, dark mode during a broadcast | READY | The camera closes and viewers see "Back in a moment"; it returns by itself | page, emulator | Phone calls: BLOCKED, needs a phone |
| Continue on another device | READY | The new device asks, the old one is told and stops | server, journey | – |
| End, with proof that camera and microphone are off | READY | Devices close before the server is asked; the media room is deleted | page, journey, emulator | – |
| Screen sharing, recording, streaming software (RTMP, WHIP) | NOT SUPPORTED | – | – | Recording and ingest belong into Hami Media |

### Chat and safety

| Feature | State | How it works | Tests | Limits, and the next step |
|---|---|---|---|---|
| Room chat | READY | The server sets the sender; order, no duplicates, history of 30 days; independent of the video | server, journey | One server process. Next: a message broker, if there are several |
| Who may write | READY | Everybody, accounts, or nobody | server | – |
| Delete messages, remove people | READY | Ends their video, chat and access at once | server, journey | – |
| Hide a person's messages for oneself | READY WITH LIMITATIONS | Kept in the browser | by hand | No automatic test |
| Reports, and an administrator who acts on them | READY WITH LIMITATIONS | Dismiss, delete the message, end the broadcast, suspend the account | server | Somebody must read them. No automatic detection, no alarm, no appeal |
| Privacy notice, rules, contact | READY WITH LIMITATIONS | The page shows the links that the operator sets | server | The texts are the operator's duty; app stores ask for them |
| Payments, gifts, followers, notifications | NOT SUPPORTED | – | – | Would be tables and routes of the application server |

### Running it

| Feature | State | How it works | Tests | Limits, and the next step |
|---|---|---|---|---|
| Try it on one computer | READY WITH LIMITATIONS | `npm run dev` | by hand | No automatic test; tried on macOS |
| Public server with HTTPS, TURN, backup, rollback | UNVERIFIED | `/api/ready` separates application dependencies from public media; `publicMediaReady` stays false because the endpoint does not ingest cross-network evidence. See [deployment instructions](../../../deploy/README.md) | readiness regression and settings checks | BLOCKED: needs a public UDP-capable host or relay and two devices on different networks |
| Networks that allow only a relay | UNVERIFIED | TURN over UDP; TURN over TLS is documented | 11 minutes through a relay on one computer | Same |
| Android app | READY WITH LIMITATIONS | WebView around the same page; signed release, byte-identical rebuilds | emulator, offline `:app:assembleDebug` | Build verified; no phone install/runtime test in this release check; not in a store |
| Web app | READY WITH LIMITATIONS | The same page | journey | Only Chromium is tested |
| iPhone app | NOT SUPPORTED | – | – | The page may work in Safari: UNVERIFIED |
| Many viewers | BLOCKED | The application server handled 500 people without video at 6 % of one core | script on one Mac | Video for many viewers needs a Linux server and load generators; see T05 in [MASTER-TRACK](../../../docs/MASTER-TRACK.md) |

## Later: where each idea belongs

The page and the application server never ask "which transport is this?". They need only these contracts, and
each can get another implementation without a change of the others:

| Contract | Today | What may change behind it |
|---|---|---|
| `Viewer` (`web/js/viewer.js`): `start`, `stop`, `tiles` (one `MediaStream` for each host), states | `HamiClient` over WebRTC | Any receiver that delivers a `MediaStream` and can say when the last picture came |
| `Publisher` (`web/js/publisher.js`): `start`, `stop`, states | `HamiClient` over WebRTC | Native capture, other senders |
| Answer of `POST /api/rooms/:id/token`: `{token, room, participantId, serverUrl}` | One media server | `serverUrl` may name another server for each broadcast or viewer. `broadcasts.media_server` already stores the choice |
| `Media` (`demo-server/media.mjs`): rooms, tokens, statistics, cutting somebody off | Hami Media's HTTP interface | A registry of several media servers |
| `capabilities` in `GET /api/config`, and its number `api` | `transports: ["sfu"]` | A server names a new ability there. A page that does not know it ignores it; a page that is too old for `api` asks for an update |

There is deliberately no adapter layer without a second implementation. An idea below becomes work when its
condition is met. Until then nothing in the app offers it.

**Belongs to:** App = page and Android app, Server = application server, Engine = Hami Media, Infra = deployment.

| Capability | Belongs to | State | What is there | Condition to start, or what the app would need |
|---|---|---|---|---|
| RTP forwarding, NACK repair, PLI/FIR, cached key frame for a fast start | Engine | READY | Used by every broadcast | – |
| Simulcast, adaptive layers | Engine | READY WITH LIMITATIONS | H.264 only, viewer estimate by REMB | Browsers without REMB are not adapted |
| Pause of unwatched video | Engine, App | READY | `pauseUnwatched` | – |
| RTX, FEC, SVC | Engine | NOT SUPPORTED | Repairs repeat the original packet | Nothing in the app |
| Sound before picture | Engine, App | READY WITH LIMITATIONS | Sound continues when the picture stops; "sound only" by hand | Automatic fall-back to sound: a rule in `Viewer` |
| Sound and picture in step | Engine | READY WITH LIMITATIONS | One stream for each host since this version | About 60 ms late on bad networks; the publisher's own clock is not passed on |
| ICE, STUN, TURN over UDP | Engine, Infra | READY WITH LIMITATIONS | One computer | Real networks |
| TURN over TCP and TLS | Engine, Infra | UNVERIFIED | In the media server, tested on one computer | A public server |
| ICE restart | Engine | NOT SUPPORTED | The SDK makes a new connection instead, and `Viewer` keeps the old picture until it plays | Nothing in the app |
| Private network (LAN) | Engine, Infra | UNVERIFIED | `HAMI_SFU_ICE_PRIVATE_NETWORK`; no test between two devices has passed | HTTPS inside the network, for the camera |
| IPv6 | Engine, Infra | UNVERIFIED | One address family for each server | A test with IPv6-only clients |
| Several media servers, regions, room affinity | Server, Engine | FUTURE | One server; the contracts above | T08: media between servers. The client must never guess a server |
| Health of servers, recovery on another one | Server, Infra | FUTURE | The application server already restores a broadcast after a restart of its media server | T08 |
| Edge distribution, regional groups, relay trees | Engine, Infra | FUTURE | – | T08 |
| Direct connections between people (`HamiDirectPeer`) | Engine | FUTURE | Experimental in the SDK; Hami Live blocks its signaling | Consent of both sides, because it reveals addresses |
| `PeerTree` (viewers pass video on) | Engine, research | FUTURE | A planner without enforcement | Proof on real phones, consent, data and battery costs |
| `LiveState` (small states instead of video) | Engine, App | FUTURE | A binary format for states up to 60 KiB | A use in the app, such as a shared scoreboard. It cannot carry camera pictures |
| Hami Core | Engine, research | FUTURE | Experiments in `internal/hamicore` | An advantage measured on the serve path |
| Zero-Media-Transfer, HDMS | Research | FUTURE | Hypotheses parked in T10 | Proof first; see MASTER-TRACK |
| IP multicast, shared local distribution, common repair packets | Transport adapter, research | FUTURE | Browsers cannot receive multicast | A native receiver with the `Viewer` contract, and always a fall-back to WebRTC |
| 5G MBS, radio, single-frequency networks, optical broadcast | Transport adapter, Infra, research | FUTURE | Nothing; needs operators and special receivers | Same. Must never be shown on devices that lack it |
| The same moment for everybody (synchronized playback) | Engine, App | FUTURE | – | The publisher's clock, passed on by the engine |
