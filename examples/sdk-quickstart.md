# Local SDK quickstart

This loopback-only example creates a temporary Hami room, mints a short-lived
publisher token and viewer token with the Node backend SDK, and opens an
uncredentialed local dashboard with links to the existing browser examples.
The dashboard only runs on `127.0.0.1`; do not expose it to a network.

1. In one terminal, set a private HMAC key and an admin key (both at least 32
   bytes) and start Hami:

   ```sh
   export HAMI_SFU_HMAC_KEY='replace-with-a-private-random-value-of-32-bytes-or-more'
   export HAMI_ADMIN_KEY='replace-with-a-different-private-random-value-of-32-bytes-or-more'
   go run . -mode=serve -serve-listen=127.0.0.1:8080
   ```

2. In another terminal, with the same two environment values set, run:

   ```sh
   HAMI_URL=http://127.0.0.1:8080 node examples/sdk-quickstart.mjs
   ```

3. Open the printed local dashboard URL. Open the publisher first, grant
   camera/microphone permissions, then open the viewer. The token is placed in
   each link's fragment so it is not sent in the page request, and the browser
   example removes it from the address bar after reading it.
4. Stop the quickstart process with Ctrl-C to delete its temporary room.

This verifies the room/token API flow, not remote networking or browser media
quality. For remote use, provide HTTPS and correct ICE/TURN reachability; do not
reuse this loopback dashboard as a production token-issuance service.
