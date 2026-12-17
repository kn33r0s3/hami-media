# Single-host Hami Live deployment

This guide wires the customer app, Hami SFU and Hami TURN process onto one
UDP-capable Linux host. The app/API is the public HTTPS origin; Hami SFU HTTP
signaling and administration remain loopback-only. WebRTC media goes directly
over the configured UDP paths.

**Deployment scope:** this is a single-host pilot deployment. Hami Live's
current app database is a single-process JSON store, not a multi-instance
transactional database. The included serve-mode defaults admit at most 500
viewers across the process. Neither a healthy HTTP endpoint nor this guide
proves public media or a 5,000-viewer capacity target.

## 1. Host prerequisites

Use a Linux host with:
- a globally routable IPv4 or IPv6 address, not CGNAT;
- Node.js 22 or newer and npm;
- Go 1.26 or newer for building Hami Media (or a binary built for this host);
- DNS names for the app (for example `live.example.com`) and TURN (for example `turn.example.com`);
- permission to open/forward the UDP ranges below.

Do not use a serverless or HTTP-only hosting service for the SFU/TURN processes.

## 2. Build and install Hami Media and the app

```sh
sudo git clone https://github.com/kn33r0s3/hami-media.git /opt/hami-media
cd /opt/hami-media
sudo git switch main
sudo go build -trimpath -o hami-media .
sudo install -m 0755 hami-media /usr/local/bin/hami-media
```

Create the unprivileged service identity and state/secret directories:

```sh
sudo useradd --system --home /nonexistent --shell /usr/sbin/nologin hami-media
sudo install -d -o root -g hami-media -m 0750 /etc/hami-media
sudo install -d -o hami-media -g hami-media -m 0750 /var/lib/hami-live
```

Generate the two owner-only media secrets:

```sh
openssl rand -hex 32 | sudo tee /etc/hami-media/hmac.key >/dev/null
openssl rand -hex 32 | sudo tee /etc/hami-media/turn-rest.secret >/dev/null
sudo chown hami-media:hami-media /etc/hami-media/hmac.key /etc/hami-media/turn-rest.secret
sudo chmod 0600 /etc/hami-media/hmac.key /etc/hami-media/turn-rest.secret
```

Build the app's browser bundle from the same repository checkout:

```sh
cd /opt/hami-media/examples/android/hami-live
sudo npm install
sudo npm run check
sudo npm run build
```

The app backend serves its HTML, built HamiClient bundle, JSON-backed API and
same-origin `/media` proxy from one origin. The Android app's API origin is
selected by the operator at APK build time; customers never enter a server URL.

## 3. Configure the SFU, TURN and app backend

Copy both example env files and replace every placeholder:

```sh
sudo install -o root -g hami-media -m 0640 deploy/serve.env.example /etc/hami-media/serve.env
sudo install -o root -g hami-media -m 0640 deploy/live.env.example /etc/hami-media/live.env
sudoedit /etc/hami-media/serve.env
sudoedit /etc/hami-media/live.env
```

Set the same random `HAMI_ADMIN_KEY` in both files. Use the same HMAC key
file and TURN REST shared-secret file in all services. Set
`HAMI_SFU_ICE_PUBLIC_IP` and `HAMI_SFU_TURN_RELAY_IP` to the actual public
address assigned/routed to this host. Set `HAMI_SFU_TURN_URL` to the public
TURN DNS name. Do not use example domains or guessed IPs.

The SFU service enforces ten publishing seats per room
(`-max-room-publishers=10`). Serve mode has a process-wide default of 100
publishers and 500 subscribers shared across all rooms. These are admission
ceilings, not measured safe capacity. This deployment does not admit 5,000
viewers by default.

## 4. Install and start services

```sh
sudo install -m 0644 deploy/hami-media-serve.service /etc/systemd/system/
sudo install -m 0644 deploy/hami-media-turn.service /etc/systemd/system/
sudo install -m 0644 deploy/hami-live-api.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now hami-media-serve hami-media-turn hami-live-api
sudo systemctl --no-pager --full status hami-media-serve hami-media-turn hami-live-api
```

The SFU HTTP listener is loopback-only on port 8080. TURN binds UDP 3478 and
allocates relay ports 49152–59152. The app backend binds loopback port 18080.
Its database is stored at `/var/lib/hami-live/demo-database.json`. The API and
media services run under the same unprivileged account so owner-only HMAC
files remain private.

## 5. Configure HTTPS

Replace `live.example.com` in `Caddyfile.example` with the app DNS name.
Install it as the Caddy site configuration and reload Caddy. Caddy terminates
HTTPS and proxies only to the Hami Live app backend on `127.0.0.1:18080`.
Do not publish the SFU HTTP listener or `/admin` endpoints directly to the
internet.

The app env file uses the private upstream
`HAMI_MEDIA_PUBLIC_URL=http://127.0.0.1:8080` and
`HAMI_MEDIA_ADMIN_URL=http://127.0.0.1:8080`; the app backend proxies only
the allowlisted HamiClient API routes.

## 6. Firewall

Allow:
- TCP 80 and 443 to Caddy (ACME and HTTPS);
- UDP 40000–49151 to the Hami SFU;
- UDP 3478 to Hami TURN;
- UDP 49152–59152 to TURN relay allocations.

Open the complete configured UDP ranges in the host firewall, cloud security
group and any upstream NAT. Caddy does not forward UDP. The SFU and TURN
advertised addresses must route to this host.

## 7. Verify and build a connected APK

Check the public app health endpoint:

```sh
curl -fsS https://live.example.com/api/health
```

Before a connected APK build, health must report `ok`,
`mediaConfigured=true`, `publicIceConfigured=true` and
`turnConfigured=true`. The manual connected-APK workflow rejects missing
configuration. Build it with the exact HTTPS app origin; never ship the generic
unconfigured developer-shell artifact as a customer APK.

Configuration flags are not proof of media reachability. Test two devices on
different networks, confirm a nominated ICE path, publish camera/microphone
media, receive decoded audio/video, and force TURN relay-only mode to verify
actual allocations and relayed RTP before calling the release connected.

## 8. Data and capacity boundary

The app database is a single-process JSON store under
`/var/lib/hami-live`. Keep one app-server instance, back it up, and do not
run multiple API replicas against this file. It currently lacks transactional
multi-instance storage, email verification/recovery, MFA and distributed
session revocation; it is not yet a horizontally scalable identity backend.

Hami serve mode defaults to 500 concurrent subscribers process-wide. Raising
that cap does not create capacity: measure real bitrate, egress, packet rates,
CPU, memory, ICE stability and sustained multi-room behavior on the target
hardware first. Use `/stats` privately and keep production evidence separate
from local and loopback tests.

## Upgrade and rollback

Build a versioned binary outside the live path, validate it, then switch the
symlink and restart the affected service. Preserve the previous binary and
known-good env files until public media and TURN smoke tests pass. Never
rotate HMAC/admin/TURN secrets without coordinating the API, SFU and TURN
processes.
