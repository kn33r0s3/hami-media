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
forward WebRTC media. The current serve mode filters ICE to loopback
interfaces, so another device cannot establish a media path with this server,
even on the same Wi-Fi. The page links are convenient for opening and
evaluating the UI, not a claim that audio/video streaming is operational.

## Hosting from a Mac

The Mac can run Hami, but a tunnel only makes the page and HTTP signaling
reachable; the media still travels over UDP WebRTC. This checkout's serve mode
currently has no supported non-loopback ICE configuration, so the launch
script is not a cross-device streaming setup.

There are two realistic Mac-hosted paths:

- **Private access:** put the Mac and viewer devices on the same Tailscale
  network, then use Tailscale Serve for the HTTPS page. Each viewer needs
  Tailscale installed and connected. Serve is for tailnet devices; Funnel is a
  public TCP proxy, not a UDP media relay. Hami would still need configurable
  ICE candidates on its Tailscale interface before this works.
- **Public browser-only access:** use a router with a reachable public IPv4
  address (not CGNAT), forward Hami's configured UDP media port range to the
  Mac, and serve the page/signaling over HTTPS with a public hostname. Hami
  needs explicit public-IP/UDP-range and browser STUN/TURN configuration.
  Those settings and a real-network verification are not implemented here.

For either option, the Mac must stay awake and its internet upload capacity
must cover the sum of all viewer bitrates. For example, 1,000 viewers at an
average 2 Mb/s each need roughly 2 Gb/s of sustained outbound media before
protocol overhead. A home Mac/uplink is suitable for a small private demo, not
an unmeasured 10,000-viewer public service.

On a MacBook, keep it on power and prevent sleep for the duration of a run:

```sh
caffeinate -is sh scripts/share-demo.sh
```

This only keeps the Mac awake; it does not enable cross-device media.

Tailscale references: [Serve](https://tailscale.com/kb/1312/serve) is
tailnet-only; [Funnel](https://tailscale.com/kb/1223/funnel) uses a TCP proxy.

The launcher needs Go, OpenSSL, curl, Python 3, and either `cloudflared` or
ngrok (with an account configured). It listens only on loopback locally and
disables ngrok's request inspector when ngrok is selected. The tunnel provider
carries the HTTPS traffic, so this is for short-lived demos only.

For an actual public broadcast without a Cloudflare Stream delivery bill, see
[the YouTube Live workflow](free-live-stream.md). This page-link demo does not
carry remote WebRTC media.
