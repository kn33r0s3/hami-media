#!/usr/bin/env python3
"""Compare Hami and LiveKit server CPU on one Linux host, one server at a time.

Run this on the load-generator machine. The server host is reached with your
existing SSH access. This is the exploratory T05 test, not the frozen T09
comparison. Procedure: docs/load-test.md, "Linux server CPU: Hami and LiveKit".
"""

import argparse
import datetime as dt
import hashlib
import ipaddress
import json
import os
from pathlib import Path
import platform
import secrets
import shlex
import statistics
import subprocess
import sys
import time

ROOT = Path(__file__).resolve().parent.parent
LABEL = "exploratory T05 Linux CPU test; not the frozen T09 comparison (LiveKit v1.13.11)"
SERVERS = ("hami", "livekit")
MEDIA_PORTS = (50000, 60000)
PRIVATE_NETWORKS = tuple(map(ipaddress.ip_network, ("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16")))
MIN_RUNS = 3
MAX_GENERATOR_CPU = 0.70   # share of all generator cores
MAX_PACING_SLIP_MS = 20    # a later frame means the generator, not the server, was late
MAX_OTHER_CPU = 0.10       # share of server-host cores used by anything but the server
SUMMARY_FIELDS = ("server_cpu_pct_core", "server_rss_mib", "server_cpu_us_per_datagram",
                  "server_cpu_pct_core_per_delivered_mbps", "delivered_mbps", "frames_complete_pct",
                  "frames_decodable_pct", "freezes", "frame_latency_ms_p95", "generator_cpu_pct_core")

SAMPLE = r"""
pid=$1
[ -r /proc/$pid/stat ] || exit 0
echo "ticks $(getconf CLK_TCK)"
echo "cores $(nproc)"
echo "uptime $(cut -d' ' -f1 /proc/uptime)"
echo "stat $(sed 's/.*) //' /proc/$pid/stat)"
echo "host $(sed -n 's/^cpu  *//p' /proc/stat)"
awk '/^VmRSS:|^VmHWM:/ {print $1, $2}' /proc/$pid/status
awk '/^Udp:/ {if (n++) print "udp_out", $5}' /proc/net/snmp
"""

STOP = r"""
pid=$1
kill "$pid" 2>/dev/null || exit 0
i=0
while kill -0 "$pid" 2>/dev/null; do
  i=$((i + 1)); [ $i -gt 40 ] && { kill -9 "$pid"; exit 0; }
  sleep 0.25
done
"""

IDENTITY = r"""
echo "system $(uname -s)"
echo "machine $(uname -m)"
echo "boot $(cat /proc/sys/kernel/random/boot_id 2>/dev/null || echo unknown)"
echo "governor $(cat /sys/devices/system/cpu/cpu0/cpufreq/scaling_governor 2>/dev/null || echo unknown)"
echo "open_files $(ulimit -n)"
echo "wmem_max $(cat /proc/sys/net/core/wmem_max 2>/dev/null || echo unknown)"
echo "rmem_max $(cat /proc/sys/net/core/rmem_max 2>/dev/null || echo unknown)"
"""


class ExperimentError(RuntimeError):
    pass


def sha256_file(path):
    return hashlib.sha256(Path(path).read_bytes()).hexdigest()


def schedule(viewers, runs, servers=SERVERS):
    """Alternate which server goes first so that drift cannot favor one."""
    plan = []
    for run in range(1, runs + 1):
        for index, count in enumerate(viewers):
            order = servers if (run + index) % 2 else tuple(reversed(servers))
            plan += [(run, count, server) for server in order]
    return plan


def parse_pairs(text):
    pairs = {}
    for line in text.splitlines():
        key, _, value = line.strip().partition(" ")
        pairs[key.rstrip(":")] = value.strip()
    return pairs


def server_usage(before, after):
    """Turn two /proc samples into server usage; None when /proc is missing."""
    if not before or not after:
        return None
    ticks, cores = int(before["ticks"]), int(before["cores"])
    elapsed = float(after["uptime"]) - float(before["uptime"])

    def process(sample):
        fields = sample["stat"].split()
        return (int(fields[11]) + int(fields[12])) / ticks  # utime + stime

    def host(sample):
        values = [int(value) for value in sample["host"].split()[:8]]
        return (sum(values) - values[3] - values[4]) / ticks  # all but idle and iowait

    cpu = process(after) - process(before)
    datagrams = int(after["udp_out"]) - int(before["udp_out"])
    return {
        "server_window_seconds": elapsed,
        "server_cpu_pct_core": 100 * cpu / elapsed,
        "server_rss_mib": int(after["VmRSS"]) / 1024,
        "server_peak_rss_mib": int(after["VmHWM"]) / 1024,
        "server_udp_out_datagrams": datagrams,
        "server_cpu_us_per_datagram": 1e6 * cpu / datagrams if datagrams else None,
        "other_cpu_share": max(0.0, host(after) - host(before) - cpu) / elapsed / cores,
    }


def invalid_reasons(record, generator_cores):
    reasons = []
    if record["server_cpu_pct_core"] is None:
        reasons.append("no Linux /proc samples for the server")
    if record["generator_cpu_pct_core"] > 100 * generator_cores * MAX_GENERATOR_CPU:
        reasons.append("load generator CPU was above 70% of its cores")
    if record["pacing_slip_ms_max"] > MAX_PACING_SLIP_MS:
        reasons.append("load generator sent a frame more than 20 ms late")
    if record["unknown_payloads"]:
        reasons.append("viewers received payloads that are not in the clip")
    if (record.get("other_cpu_share") or 0) > MAX_OTHER_CPU:
        reasons.append("other work used more than 10% of the server host")
    return reasons


def summarize(records):
    """Median and range of valid runs. Invalid runs are counted, never dropped silently."""
    table = {}
    for record in records:
        table.setdefault((record["viewers"], record["server"]), []).append(record)
    rows = []
    for (viewers, server), group in sorted(table.items()):
        valid = [record for record in group if not record["invalid_reasons"]]
        row = {"viewers": viewers, "server": server, "valid_runs": len(valid), "invalid_runs": len(group) - len(valid)}
        for field in SUMMARY_FIELDS:
            values = [record[field] for record in valid if record.get(field) is not None]
            row[field] = {"median": statistics.median(values), "min": min(values), "max": max(values)} if values else None
        rows.append(row)
    return rows


class Host:
    """The server host: a shell over SSH, or this machine for a smoke test."""

    def __init__(self, ssh):
        self.prefix = ["ssh", "-o", "BatchMode=yes", ssh] if ssh else []

    def command(self, script, *args):
        words = ["sh", "-c", script, "sh", *map(str, args)]
        return [*self.prefix, shlex.join(words)] if self.prefix else words

    def run(self, script, *args, data=None, check=True, timeout=120):
        result = subprocess.run(self.command(script, *args), input=data, capture_output=True, timeout=timeout)
        output = result.stdout.decode(errors="replace")
        if check and result.returncode:
            raise ExperimentError(f"server host command failed ({result.returncode}): "
                                  f"{(output + result.stderr.decode(errors='replace')).strip()[-600:]}")
        return output.strip()

    def run_file(self, path, *args):
        """Run one of this repository's scripts on the host without installing it."""
        return self.run('script=$(cat); sh -c "$script" sh "$@"', *args, data=path.read_bytes())


def livekit_config(options, listen_address):
    config = {
        "port": options.port, "bind_addresses": [listen_address], "logging": {"level": "warn"},
        "rtc": {"tcp_port": options.port + 1, "port_range_start": MEDIA_PORTS[0], "port_range_end": MEDIA_PORTS[1],
                "use_external_ip": False, "node_ip": options.server_ip},
    }
    if options.smoke:
        config["rtc"]["enable_loopback_candidate"] = True
        config["rtc"]["interfaces"] = {"includes": ["lo", "lo0"]}
    return json.dumps(config)  # JSON is valid YAML


def start_server(host, options, server, binary, log, secret):
    """Start a fresh server. The secret travels on stdin and stays out of argv."""
    listen = options.bind or options.server_ip
    if server == "hami":
        settings = {"HAMI_SFU_ROOM": "demo"}
        if not options.smoke:
            settings.update(HAMI_SFU_ICE_PUBLIC_IP=options.server_ip, HAMI_SFU_ICE_PORT_MIN=str(MEDIA_PORTS[0]),
                            HAMI_SFU_ICE_PORT_MAX=str(MEDIA_PORTS[1]))
            if any(ipaddress.ip_address(options.server_ip) in network for network in PRIVATE_NETWORKS):
                settings["HAMI_SFU_ICE_PRIVATE_NETWORK"] = "true"  # the operator named a LAN address
        key = 'HAMI_SFU_HMAC_KEY="$secret"'
        command = [binary, "-mode", "serve", "-serve-listen", f"{listen}:{options.port}"]
    else:
        settings = {"LIVEKIT_CONFIG": livekit_config(options, listen)}
        key = 'LIVEKIT_KEYS="linuxcpu: $secret"'
        command = [binary]
    exports = " ".join(f"{name}={shlex.quote(value)}" for name, value in settings.items())
    script = (f"read -r secret\n{exports} {key} nohup {shlex.join(command)} "
              f">{shlex.quote(log)} 2>&1 </dev/null & echo $!")
    pid = int(host.run(script, data=(secret + "\n").encode()))
    time.sleep(2.5)
    if host.run('kill -0 "$1" 2>/dev/null && echo up || true', pid) != "up":
        raise ExperimentError(f"{server} did not start: " + host.run('tail -n 5 "$1"', log))
    return pid


def one_run(host, options, generator, server, binary, viewers, log, profile=None):
    secret = secrets.token_hex(32)
    pid = start_server(host, options, server, binary, log, secret)
    profiler = None
    try:
        command = [str(generator), "-server", server, "-addr", f"{options.server_ip}:{options.port}",
                   "-clip", str(options.clip), "-viewers", str(viewers), "-seconds", str(options.seconds)]
        if options.smoke:
            command.append("-loopback")
        process = subprocess.Popen(command, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
        process.stdin.write(secret + "\n")
        process.stdin.close()
        samples, result = [], None
        for line in process.stdout:
            if line.startswith("WINDOW_"):
                samples.append(parse_pairs(host.run(SAMPLE, pid)))
                if line.startswith("WINDOW_START") and profile:
                    profiler = subprocess.Popen(host.command(
                        'perf record -F 199 -g -p "$1" -o "$2" -- sleep "$3" 2>&1', pid, profile, options.seconds - 2),
                        stdout=subprocess.PIPE, text=True)
            elif line.startswith("{"):
                result = json.loads(line)
        errors = process.stderr.read().strip()
        if process.wait() or result is None or len(samples) != 2:
            raise ExperimentError(f"load generator failed: {errors[-600:]}")
        usage = server_usage(*samples) or {"server_cpu_pct_core": None}
        if usage["server_cpu_pct_core"] is not None and result["delivered_mbps"]:
            usage["server_cpu_pct_core_per_delivered_mbps"] = usage["server_cpu_pct_core"] / result["delivered_mbps"]
        return {**result, **usage}
    finally:
        if profiler:
            print(profiler.communicate()[0].strip()[-400:], file=sys.stderr)
        host.run(STOP, pid, check=False)


def tree_state():
    """Identify the exact source: commit, plus a hash over all uncommitted work."""
    def git(*args):
        return subprocess.run(["git", *args], cwd=ROOT, check=True, capture_output=True).stdout
    digest = hashlib.sha256(git("diff", "HEAD", "--binary"))
    untracked = sorted(filter(None, git("ls-files", "--others", "--exclude-standard", "-z").decode().split("\0")))
    for name in untracked:
        digest.update(name.encode() + b"\0" + (ROOT / name).read_bytes())
    return {"hami_commit": git("rev-parse", "HEAD").decode().strip(),
            "hami_working_tree_sha256": digest.hexdigest(), "hami_untracked_files": len(untracked)}


def build(out, identity):
    architectures = {"x86_64": "amd64", "amd64": "amd64", "aarch64": "arm64", "arm64": "arm64"}
    target = {"GOOS": identity["system"].lower(), "GOARCH": architectures[identity["machine"]], "CGO_ENABLED": "0"}
    subprocess.run(["go", "build", "-trimpath", "-o", str(out / "hami-media"), "."], cwd=ROOT, check=True, env={**os.environ, **target})
    subprocess.run(["go", "build", "-trimpath", "-o", str(out / "linuxcpu"), "./scripts/linuxcpu"], cwd=ROOT, check=True)


def check_hosts(options, server, generator):
    if options.smoke:
        return f"NONE: smoke test on one {server['system']} machine; proves only that the kit runs"
    if server["system"] != "Linux":
        raise ExperimentError(f"server host runs {server['system']}, not Linux")
    if server["boot"] == generator["boot"] != "unknown":
        raise ExperimentError("server and load generator are the same machine; use two machines")
    return "Linux server host with a separate load generator"


def parse_args(argv=None):
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--server-ssh", help="SSH destination of the Linux server host")
    parser.add_argument("--server-ip", default="127.0.0.1", help="IPv4 address that viewers use to reach the server host; may be a LAN address")
    parser.add_argument("--bind", help="listen address on the server host, if it differs from --server-ip")
    parser.add_argument("--port", type=int, default=8190)
    parser.add_argument("--livekit-bin", help="path of livekit-server on the server host; it is never downloaded")
    parser.add_argument("--clip", type=Path, required=True, help="raw Annex-B H.264 clip, 30 fps")
    parser.add_argument("--viewers", default="10,50,150")
    parser.add_argument("--runs", type=int, default=MIN_RUNS)
    parser.add_argument("--seconds", type=int, default=60)
    parser.add_argument("--profile", action="store_true", help="add one unmeasured perf run per server at the largest viewer count")
    parser.add_argument("--smoke", action="store_true", help="try the kit on this machine only; never evidence")
    parser.add_argument("--out", type=Path)
    options = parser.parse_args(argv)
    options.viewers = [int(value) for value in options.viewers.split(",")]
    if min(options.viewers) < 1 or options.seconds < 5 or options.runs < 1:
        parser.error("viewer counts and runs must be positive, and --seconds at least 5")
    if options.smoke == bool(options.server_ssh):
        parser.error("use either --server-ssh with --server-ip, or --smoke")
    if not options.smoke and (options.runs < MIN_RUNS or not options.livekit_bin):
        parser.error(f"a measured experiment needs --livekit-bin and at least {MIN_RUNS} runs")
    try:
        ipaddress.IPv4Address(options.server_ip)
    except ValueError:
        parser.error("--server-ip must be one IPv4 address")
    if not options.clip.is_file():
        parser.error("clip does not exist")
    return options


def main(argv=None):
    options = parse_args(argv)
    host = Host(options.server_ssh)
    stamp = dt.datetime.now(dt.timezone.utc).strftime("%Y%m%dT%H%M%SZ")
    out = options.out or ROOT / "results" / f"linux-cpu-t05-{stamp}"
    identity = parse_pairs(host.run(IDENTITY))
    generator_identity = parse_pairs(Host(None).run(IDENTITY))
    evidence = check_hosts(options, identity, generator_identity)
    out.mkdir(parents=True)
    build(out, identity)
    manifest = {
        "label": LABEL, "evidence": evidence, "started_utc": stamp, **tree_state(),
        "build_go_version": subprocess.run(["go", "version"], check=True, capture_output=True, text=True).stdout.strip(),
        "hami_binary_sha256": sha256_file(out / "hami-media"), "clip_sha256": sha256_file(options.clip),
        "viewers": options.viewers, "runs": options.runs, "seconds": options.seconds,
        "server_host": {key: value for key, value in identity.items() if key != "boot"},
        "generator_host": {"system": platform.system(), "release": platform.release(), "machine": platform.machine(), "cores": os.cpu_count()},
    }
    binaries = {"hami": str(out / "hami-media"), "livekit": options.livekit_bin}
    remote = None
    records, profiles = [], {}
    try:
        remote = host.run("mktemp -d")
        if not options.smoke:
            host.run_file(ROOT / "scripts" / "host-preflight.sh", "--", "true")
            hardware = json.loads(host.run_file(ROOT / "scripts" / "record-hardware.sh"))
            hardware.pop("network_interfaces", None)  # holds addresses
            hardware.pop("main_go_sha256", None)      # there is no checkout on the server host
            manifest["server_hardware"] = hardware
            binaries["hami"] = f"{remote}/hami-media"
            host.run('cat > "$1" && chmod 700 "$1"', binaries["hami"], data=(out / "hami-media").read_bytes(), timeout=600)
        servers = tuple(server for server in SERVERS if binaries[server])
        if "livekit" in servers:
            manifest["livekit_version"] = host.run('"$1" --version', options.livekit_bin)
            manifest["livekit_binary_sha256"] = host.run(
                '{ sha256sum "$1" 2>/dev/null || shasum -a 256 "$1"; } | cut -d" " -f1', options.livekit_bin)
        (out / "manifest.json").write_text(json.dumps(manifest, indent=2) + "\n")
        for run, viewers, server in schedule(options.viewers, options.runs, servers):
            log = f"{remote}/{server}-{viewers}-{run}.log"
            record = {"run": run, **one_run(host, options, out / "linuxcpu", server, binaries[server], viewers, log)}
            record["invalid_reasons"] = invalid_reasons(record, os.cpu_count())
            records.append(record)
            with (out / "runs.jsonl").open("a") as stream:
                stream.write(json.dumps(record) + "\n")
            cpu = record["server_cpu_pct_core"]
            print(f"run {run} {server:8} viewers={viewers:<4} cpu={'n/a' if cpu is None else f'{cpu:.1f}%'} "
                  f"complete={record['frames_complete_pct']:.2f}% decodable={record['frames_decodable_pct']:.2f}% "
                  f"{'; '.join(record['invalid_reasons']) or 'valid'}", flush=True)
            time.sleep(1 if options.smoke else 5)
        if options.profile:
            for server in servers:
                data = f"{remote}/{server}.perf"
                one_run(host, options, out / "linuxcpu", server, binaries[server], max(options.viewers), f"{remote}/{server}-profile.log", data)
                report = host.run('perf report --stdio --no-children -i "$1" 2>&1 | head -n 400', data, check=False)
                (out / f"{server}-perf.txt").write_text(report + "\n")
                profiles[server] = f"{server}-perf.txt"
    finally:
        if remote:
            logs = host.run('cd "$1" && tail -n 40 ./*.log 2>/dev/null', remote, check=False)
            (out / "server-logs.txt").write_text(logs + "\n")
            host.run('rm -r -- "$1"', remote, check=False)
        (out / "summary.json").write_text(json.dumps(
            {"label": LABEL, "evidence": evidence, "rows": summarize(records), "profiles": profiles}, indent=2) + "\n")
    print(f"evidence: {evidence}\nsaved: {out}")
    return 1 if any(record["invalid_reasons"] for record in records) and not options.smoke else 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except (ExperimentError, subprocess.SubprocessError, OSError) as error:
        print(f"linux-cpu-experiment: {error}", file=sys.stderr)
        sys.exit(1)
