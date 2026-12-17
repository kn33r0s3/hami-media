# Self-hosted Hami-media service

This unit runs the browser-facing SFU `-mode serve`, not the internal M7-H
proof harness. It enforces the Hami Live product contract of at most **10
publishers per room** with `-max-room-publishers=10`.

## Install

1. Build on the target Linux host (Go 1.26+), or copy a binary built for the
   target architecture:

   ```sh
   go build -trimpath -o hami-media .
   sudo install -m 0755 hami-media /usr/local/bin/hami-media
   ```

2. Create the service account and secret directory:

   ```sh
   sudo useradd --system --home /nonexistent --shell /usr/sbin/nologin hami-media
   sudo install -d -o root -g hami-media -m 0750 /etc/hami-media
   openssl rand -hex 32 | sudo tee /etc/hami-media/hmac.key >/dev/null
   sudo chown hami-media:hami-media /etc/hami-media/hmac.key
   sudo chmod 0600 /etc/hami-media/hmac.key
   ```

3. Copy `serve.env.example` to `/etc/hami-media/serve.env`, set the actual
   globally routable public address, select an unused UDP range, then protect
   the file:

   ```sh
   sudo install -o root -g hami-media -m 0640 serve.env.example /etc/hami-media/serve.env
   sudoedit /etc/hami-media/serve.env
   ```

4. Install the service and start it:

   ```sh
   sudo install -m 0644 hami-media-serve.service /etc/systemd/system/hami-media-serve.service
   sudo systemctl daemon-reload
   sudo systemctl enable --now hami-media-serve
   sudo systemctl status hami-media-serve
   ```

5. Put the HTTP listener behind a trusted HTTPS reverse proxy. A starter
   Caddyfile is in `Caddyfile.example`. Set DNS for the domain, install Caddy,
   and load the config. Do not expose the plain HTTP listener to the internet.

## Firewall and networking

- TCP 443: HTTPS reverse proxy for HTTP signaling, SSE and web assets.
- TCP 80: optional ACME HTTP challenge / redirect, depending on proxy setup.
- UDP 40000–49151: the example Hami ICE range (9,152 ports). Open the exact range configured
  in `serve.env` and route it to this host.
- The configured public IP must be globally routable and assigned or routed
  to this server. A private LAN address, CGNAT address, or HTTP tunnel URL is
  not a public ICE address.
- If clients require TURN, separately deploy and verify the TURN listener on
  UDP 3478 and its relay allocation range UDP 49152–59152. Keep that relay
  range separate from the SFU ICE range. The remote NAT-restricted TURN path
  is not certified by the current repository evidence.

The reverse proxy does not forward UDP. A green HTTPS `/health` response
does not prove that WebRTC media can connect. Before public use, test from a
remote device/network and confirm decoded audio/video on both publisher and
viewer.

## Operational boundary

The systemd unit pins each room to ten publishers. Serve mode otherwise
defaults to a process-wide ceiling of 100 publishers and 500 subscribers;
these are admission limits, not measured safe capacity. In particular, the
shipped configuration does **not** admit 5,000 viewers. Do not raise the
subscriber ceiling to 5,000 until matched hardware, bitrate, egress and
sustained multi-room tests justify it. Monitor `/stats`, keep the metrics
listener private, and establish load/soak tests before public scale. See [developer integration](../docs/developer-integration.md)
and [known limitations](../docs/known-limitations.md).

If the backend token-issuer service runs under a different Unix account from
the SFU, do not make the key group-readable or world-readable: the server
refuses files readable by group or others. Provision the same secret through
a secret manager or a dedicated private secret mount for both identities.

## Upgrade and rollback

Build and copy a versioned binary outside the live path, verify it, and keep
the previous binary for rollback:

```sh
go build -trimpath -o hami-media-vNEXT .
sudo install -m 0755 hami-media-vNEXT /usr/local/bin/hami-media-vNEXT
/usr/local/bin/hami-media-vNEXT -h >/dev/null
sudo ln -sfn /usr/local/bin/hami-media-vNEXT /usr/local/bin/hami-media
sudo systemctl restart hami-media-serve
sudo systemctl is-active hami-media-serve
curl -f http://127.0.0.1:8080/health
```

Before rotating the HMAC key or admin key, notify issuers and stop accepting
new sessions during the overlap; there is no multi-key verification state.
Rollback by restoring the previous versioned binary with `ln -sfn`, then
restart and verify `/health` and the reverse-proxy route. Preserve one
previous binary and known-good `serve.env` until health and a loopback media
smoke test pass. This is an operator procedure, not remote host or public
network certification.

