# Share the browser demo

The one-command demo launcher builds Hami, creates a temporary signing key,
starts the browser server and a public HTTPS tunnel, mints role-specific links,
checks the public health endpoint, and prints them for sharing:

```sh
sh scripts/share-demo.sh
```

Open the **Streamer** link on the device that will publish. Open the **Viewer**
link on the device that will watch. Camera and microphone permission must be
allowed on the streamer device. Keep the terminal running; press Ctrl-C to stop
the server and tunnel. Both tokens expire after 30 minutes and are invalidated
when the temporary server key is removed at shutdown. It prefers a
Cloudflare Quick Tunnel when `cloudflared` is installed (no account required),
and uses ngrok only when `cloudflared` is not installed. If the selected
tunnel fails to start or pass its health check, the launcher exits with the
tunnel log rather than switching providers. ngrok may show a first-visit
warning; accept it and reopen the original role link.

Treat the links like passwords. Anyone with the streamer link can publish to
the demo room; anyone with the viewer link can join it. The links place the
short-lived token in the URL fragment, which is not sent in the initial HTTP
request; each page removes it from the address bar after reading it. The demo
still sends the token in HTTPS API requests through the selected tunnel
provider. Use only disposable demo tokens and do not use this setup for private
or production content.

## Important WebRTC limitation

The tunnel makes the web pages and HTTP signaling reachable. It does **not**
forward WebRTC media. This launcher leaves ICE at its loopback-only default,
so a remote device cannot establish a media path even though it can load the
pages and reach HTTP signaling. The page links are convenient for opening and
evaluating the UI, not a claim that remote audio/video streaming is
operational.

## Hosting from a Mac

The `serve` mode has opt-in public ICE configuration:
`HAMI_SFU_ICE_PUBLIC_IP`, `HAMI_SFU_ICE_PORT_MIN`, and
`HAMI_SFU_ICE_PORT_MAX`. The address must be globally routable; private
LAN addresses are rejected unless you opt in to
[private network mode](public-media-deployment.md#private-network-deployment).
Do not combine that mode with this launcher: its public tunnel would give
remote viewers your internal address, which they cannot reach. The launch script does not set these
values. A router, cloud firewall, or host firewall must route the complete UDP
range to Hami. Serve mode does not terminate TLS, so serve the pages and
signaling through a trusted HTTPS reverse proxy or tunnel. A TCP tunnel does
not proxy the media ports.

One possible unverified deployment is a host with a reachable public IPv4
address (not CGNAT), a forwarded UDP media range, and HTTPS signaling. The
code exposes the public ICE settings, but this repository has not passed a
remote-network browser test. Do not treat successful HTTP health checks or
local loopback tests as evidence that this path works.

The Mac must stay awake and its internet upload capacity
must cover the sum of all viewer bitrates. For example, 1,000 viewers at an
average 2 Mb/s each need roughly 2 Gb/s of sustained outbound media before
protocol overhead. A home Mac/uplink is suitable for a small private demo, not
an unmeasured 10,000-viewer public service.

On a MacBook, keep it on power and prevent sleep for the duration of a run:

```sh
caffeinate -is sh scripts/share-demo.sh
```

This only keeps the Mac awake; it does not enable cross-device media.

The launcher needs Go, OpenSSL, curl, Python 3, and either `cloudflared` or
ngrok (with an account configured). It listens only on loopback locally and
disables ngrok's request inspector when ngrok is selected. The tunnel provider
carries the HTTPS traffic, so this is for short-lived demos only.

For an actual public broadcast without a Cloudflare Stream delivery bill, see
[the YouTube Live workflow](free-live-stream.md). This page-link demo does not
carry remote WebRTC media.
