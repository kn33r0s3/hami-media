# Self-hosted Hami-media service

This unit runs the browser-facing SFU `-mode serve`, not the internal M7-H
proof harness.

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
   sudo chown root:hami-media /etc/hami-media/hmac.key
   sudo chmod 0640 /etc/hami-media/hmac.key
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
- UDP 40000–41000: the example Hami ICE range. Open the exact range configured
  in `serve.env` and route it to this host.
- The configured public IP must be globally routable and assigned or routed
  to this server. A private LAN address, CGNAT address, or HTTP tunnel URL is
  not a public ICE address.
- If clients require TURN, separately deploy and verify the TURN listener and
  allocation range. The remote NAT-restricted TURN path is not certified by
  the current repository evidence.

The reverse proxy does not forward UDP. A green HTTPS `/health` response
does not prove that WebRTC media can connect. Before public use, test from a
remote device/network and confirm decoded audio/video on both publisher and
viewer.

## Operational boundary

The configured publisher/subscriber/room values are admission ceilings, not
measured safe capacity. Set conservative limits for the host, monitor
`/stats`, keep the metrics listener private, and establish load/soak tests
before public scale. See [developer integration](../docs/developer-integration.md)
and [known limitations](../docs/known-limitations.md).

If the backend token-issuer service runs under a different Unix account from
the SFU, grant both service identities read access through a dedicated group
or provision the same secret through your secret manager. Do not loosen the
key file to world-readable permissions. The systemd unit runs as
`hami-media` and reads the key through the `hami-media` group; adjust the
backend service's group membership or secret mount deliberately.

