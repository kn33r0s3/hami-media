# Hami Live on one server

This guide puts Hami Live, the media server and the TURN relay on one Linux server, behind HTTPS.

**What is proven:** the parts work together on one computer, and the settings below are checked by
`python3 deploy/test_deployment_contract.py`. The database steps (create, back up, switch
the version, go back, restore) were rehearsed on a Mac. Nobody has run this guide on a real server yet. Do step 8 with
two devices on different networks before you invite people.

**Limits:** one server and one database file. The media server admits 500 viewers and 100 publishers in all
rooms together. These numbers are settings, not measured capacity.

## 1. What you need

- A Linux server with a public IP address of its own (no carrier-grade NAT) and full control over UDP ports.
- Two DNS names that point to it, here `live.example.com` and `turn.example.com`.
- Node.js 22.13 or newer with npm, [Caddy](https://caddyserver.com), and Go 1.26 or newer to build. Use the
  latest patch version of Go: older ones have known weaknesses in the standard library.

Platforms that offer only HTTP cannot run the media server.

## 2. Users and keys

```sh
sudo useradd --system --home /nonexistent --shell /usr/sbin/nologin hami-media
sudo install -d -o root -g hami-media -m 0750 /etc/hami-media
sudo install -d -o hami-media -g hami-media -m 0750 /var/lib/hami-live /var/lib/hami-live/backups
sudo install -d /opt/hami-live/releases
openssl rand -hex 32 | sudo install -o hami-media -g hami-media -m 0600 /dev/stdin /etc/hami-media/hmac.key
openssl rand -hex 32 | sudo install -o hami-media -g hami-media -m 0600 /dev/stdin /etc/hami-media/turn-rest.secret
```

## 3. Build a release

Each version gets a folder of its own, and `/opt/hami-live/current` points to the one in use. The media
server, the application server and the page always change together.

```sh
sudo git clone https://github.com/kn33r0s3/hami-media.git /opt/hami-live/releases/v1
cd /opt/hami-live/releases/v1
sudo git rev-parse HEAD   # write it down: this is the version you run
sudo env "PATH=$PATH" go build -trimpath -o hami-media .
cd examples/android/hami-live
sudo npm ci
sudo npm run build
sudo npm run check
sudo ln -sfn /opt/hami-live/releases/v1 /opt/hami-live/current
```

## 4. Settings

```sh
cd /opt/hami-live/current/deploy
sudo install -o root -g hami-media -m 0640 serve.env.example /etc/hami-media/serve.env
sudo install -o root -g hami-media -m 0640 live.env.example /etc/hami-media/live.env
sudoedit /etc/hami-media/serve.env
sudoedit /etc/hami-media/live.env
```

Replace every placeholder:

- the same new `HAMI_ADMIN_KEY` in both files (`openssl rand -hex 32`);
- `YOUR_PUBLIC_IP`: the address of this server;
- the two DNS names.

All other shared values must stay the same in both files. `HAMI_SFU_TURN_SFU_ONLY=true` makes the relay pass
traffic only to your media server: to its address, its media ports (`HAMI_SFU_ICE_PORT_MIN` to `_MAX`) and over
UDP. Without it, every guest could use it to reach any public address.

## 5. Create the database and start

```sh
cd /opt/hami-live/current/deploy
sudo -u hami-media env HAMI_LIVE_DATABASE_PATH=/var/lib/hami-live/live.sqlite node ../examples/android/hami-live/demo-server/server.mjs init
sudo install -m 0644 hami-media-serve.service hami-media-turn.service hami-live-api.service hami-live-backup.service hami-live-backup.timer /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now hami-media-serve hami-media-turn hami-live-api hami-live-backup.timer
```

Hami Live does not start without its database, so that a wrong path or a missing disk cannot look like a new,
empty service.

## 6. HTTPS

Put your DNS name into `Caddyfile.example`, install it as Caddy's configuration, and reload Caddy. Only Hami
Live is public. The media server's HTTP port and its `/admin` routes stay on this server: Hami Live passes on
the few requests that viewers and hosts need, and checks each of them.

Media tokens are part of some addresses below `/media/`. If you turn on access logs, leave out the query.

## 7. Firewall

| Port | For |
|---|---|
| TCP 80, 443 | Caddy |
| UDP 40000–49151 | live video (media server) |
| UDP 3478 | TURN relay |
| UDP 49152–59152 | relayed video |

Open them in the server's firewall and in the provider's. Leave everything else closed.

**Networks that block UDP** need a relay that looks like HTTPS. Set `HAMI_SFU_TURN_TLS_LISTEN=0.0.0.0:5349` with
`HAMI_SFU_TURN_TLS_CERT_FILE` and `HAMI_SFU_TURN_TLS_KEY_FILE`, use
`HAMI_SFU_TURN_URL=turns:turn.example.com:5349?transport=tcp` in both files, and open TCP 5349. Everybody else
still connects directly over UDP. Hami's tests cover this relay on one computer only.

## 8. Check it

```sh
curl -fsS https://live.example.com/api/ready
curl -fsS https://live.example.com/api/health
```

The first must say `"ready":true`. In the second, `mediaConfigured`, `publicIceConfigured` and `turnConfigured`
must be true. This does not prove that video arrives. So take two devices on different networks, for example a
phone on mobile data and a computer at home: go live with one, watch with the other, and check picture, sound
and chat in both directions.

Let your monitoring ask `/api/ready`. It answers with an error status and names the part that fails.

Make yourself an administrator, after you have created an account in the app:

```sh
cd /opt/hami-live/current/examples/android/hami-live
sudo -u hami-media env HAMI_LIVE_DATABASE_PATH=/var/lib/hami-live/live.sqlite node demo-server/server.mjs grant-admin YOUR_USER_NAME
```

## 9. Backups

`hami-live-backup.timer` writes a complete copy to `/var/lib/hami-live/backups` every night and keeps 14. Copy
them to another machine: they do not help if this server is lost. They contain personal data, so protect them
like the database.

To restore one:

```sh
sudo systemctl stop hami-live-api
sudo rm -f /var/lib/hami-live/live.sqlite-wal /var/lib/hami-live/live.sqlite-shm
sudo install -o hami-media -g hami-media -m 0600 /var/lib/hami-live/backups/live-DATE.sqlite /var/lib/hami-live/live.sqlite
sudo systemctl start hami-live-api
```

## 10. A new version, and back again

Build it in a new folder as in step 3, but do not change `current` yet. The running version does not notice.
Then switch:

```sh
sudo systemctl start hami-live-backup
sudo ln -sfn /opt/hami-live/releases/v2 /opt/hami-live/current
sudo systemctl restart hami-media-serve hami-media-turn hami-live-api
curl -fsS https://live.example.com/api/ready
```

Running broadcasts are interrupted for some seconds and come back by themselves.

To go back, point `current` to the old folder and restart. If the new version has changed the database, the old
one refuses to open it. Restore the copy `/var/lib/hami-live/live.sqlite.before-version-N` then, as in step 9;
what happened after the switch is lost.

Change the keys only in all files at the same time, and restart all services. Everybody who is connected then
has to connect again.

## 11. The Android app

The app contains your server's address, so you build it yourself; see
[the app's README](../examples/android/hami-live/README.md#android-app). The workflow
`.github/workflows/hami-live-preview-apk.yml` does it on GitHub, after it has checked your server's health answer.
