# Hami Go backend client

Import `github.com/kn33r0s3/hami-media/sdk/go/hami` to manage rooms, inspect
health and aggregate stats, and issue browser-compatible room/role/subject
tokens from a trusted backend.

For a complete local backend-to-browser workflow, see
[`examples/go-sdk-quickstart/`](../../examples/go-sdk-quickstart/). The example
uses this package against a running Hami `serve` process and removes its
temporary room on shutdown. This package is a backend HTTP client, not an
embedded media server.

```go
package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/kn33r0s3/hami-media/sdk/go/hami"
)

func main() {
	key, err := os.ReadFile(os.Getenv("HAMI_SFU_HMAC_KEY_FILE"))
	if err != nil {
		panic(err)
	}
	client, err := hami.NewClient(hami.Config{
		BaseURL:        "https://media.example.com",
		AdminKey:       os.Getenv("HAMI_ADMIN_KEY"),
		HMACKey:        key,
		TURNURL:        os.Getenv("HAMI_TURN_URL"),
		TURNRESTSecret: os.Getenv("HAMI_TURN_REST_SECRET"),
	})
	if err != nil {
		panic(err)
	}

	ctx := context.Background()
	if _, err := client.CreateRoom(ctx, "team-a", "H264"); err != nil {
		panic(err)
	}
	token, err := client.IssueToken("team-a", "publisher-1", hami.RolePublish, 10*time.Minute)
	if err != nil {
		panic(err)
	}
	fmt.Println("pass this short-lived token to the authenticated publisher")
	_ = token
}
```

`AdminKey`, `HMACKey`, and `TURNRESTSecret` are backend secrets and must never
be sent to a browser. Configure `TURNURL` and `TURNRESTSecret` together. When
enabled, `IssueToken` adds Pion-compatible TURN REST credentials and caps token
life at 10 minutes; otherwise, the HMAC-SHA256 token lifetime is capped at 24
hours. Publish tokens include subscribe permission for room events and chat.
The client defaults to a 10-second HTTP timeout and returns typed
`*hami.HTTPError` values for non-success API responses.

Call `client.RevokeToken(ctx, token)` when that participant's token should no
longer authorize requests. It uses the authenticated admin API. The server
stores only the token's SHA-256 fingerprint until expiry, with a 10,000-entry
bound. Expired entries are pruned when capacity is needed. Revocations are
process-local, are lost on restart, and do not terminate already-established
peer connections. Keep token TTLs short; rotate the HMAC key to invalidate all
tokens during an incident.

This package covers room lifecycle, token issuance/revocation, health and
aggregate statistics. The Node.js backend client is in `sdk/node`; the local
runnable quickstart is documented in `examples/sdk-quickstart.md`. These
packages have not yet been validated in external consumer repositories.
