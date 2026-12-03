#!/bin/sh
# Start a temporary browser demo and print short-lived streamer/viewer links.
set -eu

ROOT="$(CDPATH= cd -- "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

for command in go openssl curl python3; do
  command -v "$command" >/dev/null 2>&1 || {
    echo "share-demo: required command not found: $command" >&2
    exit 2
  }
done

if command -v cloudflared >/dev/null 2>&1; then
  TUNNEL=cloudflared
elif command -v ngrok >/dev/null 2>&1; then
  TUNNEL=ngrok
else
  echo "share-demo: install cloudflared or ngrok to create a public link" >&2
  exit 2
fi

if [ "$TUNNEL" = ngrok ] && curl --silent --fail http://127.0.0.1:4040/api/tunnels >/dev/null 2>&1; then
  echo "share-demo: ngrok's local API port 4040 is already in use; stop that ngrok session first" >&2
  exit 2
fi

PORT="$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1]); s.close()')"
STATE_DIR="$(mktemp -d "${TMPDIR:-/tmp}/hami-share-demo.XXXXXX")"
chmod 700 "$STATE_DIR"
SERVER_PID=
TUNNEL_PID=

cleanup() {
  trap - EXIT HUP INT TERM
  if [ -n "$TUNNEL_PID" ]; then
    kill "$TUNNEL_PID" 2>/dev/null || true
    wait "$TUNNEL_PID" 2>/dev/null || true
  fi
  if [ -n "$SERVER_PID" ]; then
    kill "$SERVER_PID" 2>/dev/null || true
    wait "$SERVER_PID" 2>/dev/null || true
  fi
  rm -rf "$STATE_DIR"
}
trap cleanup EXIT HUP INT TERM

umask 077
openssl rand -hex 32 > "$STATE_DIR/hmac.key"
go build -trimpath -o "$STATE_DIR/hami-media" .

export HAMI_SFU_HMAC_KEY_FILE="$STATE_DIR/hmac.key"
unset HAMI_SFU_HMAC_KEY
export HAMI_SFU_ROOM=demo
"$STATE_DIR/hami-media" -mode serve -serve-listen "127.0.0.1:$PORT" \
  > "$STATE_DIR/server.log" 2>&1 &
SERVER_PID=$!

ready=0
attempt=0
while [ "$attempt" -lt 30 ]; do
  if curl --silent --fail "http://127.0.0.1:$PORT/health" >/dev/null; then
    ready=1
    break
  fi
  if ! kill -0 "$SERVER_PID" 2>/dev/null; then
    cat "$STATE_DIR/server.log" >&2
    echo "share-demo: server exited before becoming ready" >&2
    exit 1
  fi
  attempt=$((attempt + 1))
  sleep 1
done
if [ "$ready" -ne 1 ]; then
  cat "$STATE_DIR/server.log" >&2
  echo "share-demo: server did not become ready in 30 seconds" >&2
  exit 1
fi

if [ "$TUNNEL" = cloudflared ]; then
  cloudflared tunnel --no-autoupdate --url "http://127.0.0.1:$PORT" \
    > "$STATE_DIR/cloudflared.log" 2>&1 &
  TUNNEL_PID=$!
else
  ngrok http "$PORT" --inspect=false --log="$STATE_DIR/ngrok.log" \
    --log-format=logfmt --log-level=info >/dev/null 2>&1 &
  TUNNEL_PID=$!
fi

PUBLIC_URL=
public_ready=0
attempt=0
while [ "$attempt" -lt 60 ]; do
  if ! kill -0 "$TUNNEL_PID" 2>/dev/null; then
    if [ "$TUNNEL" = cloudflared ]; then
      cat "$STATE_DIR/cloudflared.log" >&2
      echo "share-demo: cloudflared exited before creating a public link" >&2
    else
      cat "$STATE_DIR/ngrok.log" >&2
      echo 'share-demo: ngrok exited; check `ngrok config check` and your account limits' >&2
    fi
    exit 1
  fi
  if [ "$TUNNEL" = cloudflared ]; then
    PUBLIC_URL="$(python3 - "$STATE_DIR/cloudflared.log" <<'PY'
import pathlib
import re
import sys

try:
    text = pathlib.Path(sys.argv[1]).read_text()
except OSError:
    text = ""
match = re.search(r"https://[a-z0-9-]+\.trycloudflare\.com", text)
print(match.group(0) if match else "")
PY
)"
  else
    PUBLIC_URL="$(curl --silent --fail http://127.0.0.1:4040/api/tunnels 2>/dev/null |
      python3 -c 'import json,sys; data=json.load(sys.stdin); print(next((t["public_url"] for t in data.get("tunnels",[]) if t.get("public_url","").startswith("https://")), ""))' 2>/dev/null || true)"
  fi
  if [ -n "$PUBLIC_URL" ]; then
    if curl --silent --fail --max-time 5 "$PUBLIC_URL/health" >/dev/null 2>&1; then
      public_ready=1
      break
    elif [ "$TUNNEL" = cloudflared ] && [ $((attempt % 5)) -eq 0 ]; then
      # Some recursive DNS resolvers cache NXDOMAIN briefly while a new
      # Quick Tunnel hostname is propagating. Verify the edge route via DoH.
      tunnel_host="${PUBLIC_URL#https://}"
      dns_json="$(curl --silent --fail --max-time 3 \
        --resolve cloudflare-dns.com:443:1.1.1.1 \
        -H 'accept: application/dns-json' \
        "https://cloudflare-dns.com/dns-query?name=$tunnel_host&type=A" 2>/dev/null || true)"
      edge_ips="$(printf '%s' "$dns_json" |
        python3 -c 'import json,sys; print(" ".join(a["data"] for a in json.load(sys.stdin).get("Answer",[]) if a.get("type")==1))' 2>/dev/null || true)"
      for edge_ip in $edge_ips; do
        if curl --silent --fail --max-time 5 --resolve "$tunnel_host:443:$edge_ip" \
          "$PUBLIC_URL/health" >/dev/null 2>&1; then
          public_ready=1
          break
        fi
      done
      if [ "$public_ready" -eq 1 ]; then
        break
      fi
    fi
  fi
  attempt=$((attempt + 1))
  sleep 1
done
if [ "$public_ready" -ne 1 ]; then
  if [ "$TUNNEL" = cloudflared ]; then
    cat "$STATE_DIR/cloudflared.log" >&2
  else
    cat "$STATE_DIR/ngrok.log" >&2
  fi
  echo "share-demo: public link did not pass its health check in 60 seconds" >&2
  exit 1
fi

STREAMER_TOKEN="$("$STATE_DIR/hami-media" -mode mint-token \
  -token-room demo -token-roles publish -token-subject streamer-1 -token-ttl 30m)"
VIEWER_TOKEN="$("$STATE_DIR/hami-media" -mode mint-token \
  -token-room demo -token-roles subscribe -token-subject viewer-1 -token-ttl 30m)"

printf '\nHami demo is up. Open the link for the role you need:\n\n'
printf 'Streamer: %s/examples/streamer.html#token=%s\n\n' "$PUBLIC_URL" "$STREAMER_TOKEN"
printf 'Viewer:   %s/examples/viewer.html#token=%s\n\n' "$PUBLIC_URL" "$VIEWER_TOKEN"
printf 'Links expire in 30 minutes or when you stop this command (Ctrl-C).\n'
printf 'Treat each link like a password; only share it with the intended person.\n'
if [ -n "${HAMI_SFU_ICE_PUBLIC_IP:-}" ] &&
  [ -n "${HAMI_SFU_ICE_PORT_MIN:-}" ] &&
  [ -n "${HAMI_SFU_ICE_PORT_MAX:-}" ]; then
  printf 'Public ICE is configured. Route the full UDP range to this host; this\n'
  printf 'launcher checks HTTP only and does not verify remote media connectivity.\n'
else
  printf 'This launcher advertises loopback-only ICE, so remote browsers can load\n'
  printf 'the page but cannot receive media. The HTTPS tunnel does not carry WebRTC.\n'
fi
if [ "$TUNNEL" = ngrok ]; then
  printf 'ngrok may show a first-visit warning; after accepting it, reopen the original role link.\n'
fi
printf '\nLeave this terminal open while using the links. Stop with Ctrl-C.\n\n'

while kill -0 "$SERVER_PID" 2>/dev/null && kill -0 "$TUNNEL_PID" 2>/dev/null; do
  sleep 2
done

echo "share-demo: server or tunnel exited; shutting down" >&2
exit 1
