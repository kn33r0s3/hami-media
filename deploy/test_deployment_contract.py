#!/usr/bin/env python3
"""Static deployment contract checks for the single-host Hami Live bundle."""
from __future__ import annotations
import re
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
DEPLOY = ROOT / "deploy"

def read_env(name: str) -> dict[str, str]:
    values: dict[str, str] = {}
    for number, raw in enumerate((DEPLOY / name).read_text(encoding="utf-8").splitlines(), 1):
        line = raw.strip()
        if not line or line.startswith("#"):
            continue
        if "=" not in line:
            raise AssertionError(f"{name}:{number}: expected KEY=VALUE")
        key, value = line.split("=", 1)
        key, value = key.strip(), value.strip()
        if not re.fullmatch(r"[A-Za-z_][A-Za-z0-9_]*", key):
            raise AssertionError(f"{name}:{number}: invalid environment key")
        if key in values:
            raise AssertionError(f"{name}:{number}: duplicate key {key}")
        if value.startswith(("'", '"')) or value.endswith(("'", '"')):
            raise AssertionError(f"{name}:{number}: use systemd-safe unquoted values")
        values[key] = value
    return values

def contains(source: str, expected: str, label: str) -> None:
    if expected not in source:
        raise AssertionError(f"{label}: missing {expected!r}")

def main() -> None:
    serve = read_env("serve.env.example")
    live = read_env("live.env.example")
    shared = (
        "HAMI_SFU_HMAC_KEY_FILE", "HAMI_ADMIN_KEY", "HAMI_SFU_ICE_PUBLIC_IP",
        "HAMI_SFU_ICE_PORT_MIN", "HAMI_SFU_ICE_PORT_MAX", "HAMI_SFU_TURN_URL",
        "HAMI_SFU_TURN_REST_SECRET_FILE", "HAMI_SFU_TURN_LISTEN",
        "HAMI_SFU_TURN_RELAY_IP", "HAMI_SFU_TURN_REALM", "HAMI_SFU_TURN_SFU_ONLY",
    )
    for key in shared:
        if not serve.get(key) or serve.get(key) != live.get(key):
            raise AssertionError(f"{key} must match in both service env examples")
    if serve.get("HAMI_SFU_REQUIRE_PUBLIC_ICE") != "true" or live.get("HAMI_SFU_REQUIRE_PUBLIC_ICE") != "true":
        raise AssertionError("public ICE must be required in both env examples")
    if (serve.get("HAMI_SFU_ICE_PORT_MIN"), serve.get("HAMI_SFU_ICE_PORT_MAX")) != ("40000", "49151"):
        raise AssertionError("SFU UDP range must match the documented 40000-49151 range")
    if serve.get("HAMI_SFU_TURN_LISTEN") != "0.0.0.0:3478":
        raise AssertionError("TURN must bind its public UDP listener")
    if live.get("HAMI_LIVE_HOST") != "127.0.0.1" or live.get("HAMI_LIVE_PORT") != "18080":
        raise AssertionError("Hami Live API must remain loopback-bound on 18080")
    if live.get("HAMI_LIVE_DATABASE_PATH") != "/var/lib/hami-live/live.sqlite":
        raise AssertionError("Hami Live state must use its systemd StateDirectory")
    if serve.get("HAMI_TRUSTED_PROXY_CIDRS") != "127.0.0.1":
        raise AssertionError("the SFU must count joins per client, not per proxy")
    if serve.get("HAMI_SFU_TURN_SFU_ONLY") != "true":
        raise AssertionError("the public TURN server must not relay to arbitrary addresses")
    for key in ("HAMI_MEDIA_PUBLIC_URL", "HAMI_MEDIA_ADMIN_URL"):
        if live.get(key) != "http://127.0.0.1:8080":
            raise AssertionError(f"{key} must keep SFU HTTP/admin private")
    if not live.get("HAMI_LIVE_PUBLIC_URL", "").startswith("https://"):
        raise AssertionError("Hami Live public origin must use HTTPS")

    sfu = (DEPLOY / "hami-media-serve.service").read_text(encoding="utf-8")
    turn = (DEPLOY / "hami-media-turn.service").read_text(encoding="utf-8")
    api = (DEPLOY / "hami-live-api.service").read_text(encoding="utf-8")
    caddy = (DEPLOY / "Caddyfile.example").read_text(encoding="utf-8")
    contains(sfu, "-mode serve -serve-listen 127.0.0.1:8080 -max-room-publishers=10", "SFU unit")
    contains(sfu, "EnvironmentFile=/etc/hami-media/serve.env", "SFU unit")
    contains(turn, "-mode turn-server", "TURN unit")
    contains(turn, "EnvironmentFile=/etc/hami-media/serve.env", "TURN unit")
    contains(api, "EnvironmentFile=/etc/hami-media/live.env", "API unit")
    if "Requires=" in api or "BindsTo=" in api:
        raise AssertionError("API unit: accounts and chat must keep working when the SFU restarts")
    contains(api, "WorkingDirectory=/opt/hami-live/current/examples/android/hami-live", "API unit")
    contains(api, "StateDirectory=hami-live", "API unit")
    contains(api, "ReadWritePaths=/var/lib/hami-live", "API unit")
    backup = (DEPLOY / "hami-live-backup.service").read_text(encoding="utf-8")
    contains(backup, "HAMI_LIVE_DATABASE_PATH=" + live["HAMI_LIVE_DATABASE_PATH"], "backup unit")
    contains(backup, "ReadWritePaths=/var/lib/hami-live", "backup unit")
    # One switch changes the SFU, the relay, the API and the page together.
    for name, unit in (("SFU unit", sfu), ("TURN unit", turn)):
        contains(unit, "ExecStart=/opt/hami-live/current/hami-media ", name)
    if live.get("HAMI_MEDIA_BINARY") != "/opt/hami-live/current/hami-media":
        raise AssertionError("token signing must use the same release as the SFU")
    guide = (DEPLOY / "README.md").read_text(encoding="utf-8")
    for unit in sorted(DEPLOY.glob("hami-live-*")) + [DEPLOY / "hami-media-serve.service", DEPLOY / "hami-media-turn.service"]:
        contains(guide, unit.name, "deployment guide")
    caddy_directives = [
        line.strip()
        for line in caddy.splitlines()
        if line.strip() and not line.lstrip().startswith("#")
    ]
    contains("\\n".join(caddy_directives), "reverse_proxy 127.0.0.1:18080", "Caddy")
    if any("127.0.0.1:8080" in line or "/admin" in line for line in caddy_directives):
        raise AssertionError("Caddy must not expose SFU HTTP or admin endpoints")
    print("Hami Live deployment contract: PASS (single-host pilot only)")

if __name__ == "__main__":
    main()
