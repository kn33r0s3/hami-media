#!/usr/bin/env python3

import argparse
import datetime as dt
import json
import re
import subprocess
import time
from pathlib import Path


def run_text(command):
    try:
        result = subprocess.run(command, capture_output=True, text=True, timeout=5, check=False)
        return result.stdout
    except (OSError, subprocess.TimeoutExpired):
        return ""


def parse_swapusage(text):
    match = re.search(r"total\s*=\s*([0-9.]+)M.*used\s*=\s*([0-9.]+)M", text)
    if not match:
        match = re.search(r"total\s*=\s*([0-9.]+)([MG])B.*used\s*=\s*([0-9.]+)([MG])B", text)
        if match:
            total = float(match.group(1)) * (1024 if match.group(2) == "G" else 1)
            used = float(match.group(3)) * (1024 if match.group(4) == "G" else 1)
            return {"totalMiB": total, "usedMiB": used}
        return {"totalMiB": None, "usedMiB": None}
    return {"totalMiB": float(match.group(1)), "usedMiB": float(match.group(2))}


def parse_vm_stat(text):
    values = {}
    for key in ("Pages free", "Pages active", "Pages inactive", "Pages speculative",
                "Pages occupied by compressor", "Pageins", "Pageouts",
                "Swapins", "Swapouts"):
        match = re.search(rf"{re.escape(key)}:\s*([0-9]+)", text)
        if match:
            values[key] = int(match.group(1))
    page_size_match = re.search(r"page size of ([0-9]+) bytes", text)
    values["pageSizeBytes"] = int(page_size_match.group(1)) if page_size_match else None
    return values


def parse_pressure(text):
    level_match = re.search(r"System-wide memory free percentage:\s*([0-9]+)%", text)
    return {
        "freePercent": int(level_match.group(1)) if level_match else None,
        "level": None
    }


def pressure_level():
    text = run_text(["sysctl", "-n", "kern.memorystatus_vm_pressure_level"])
    try:
        level = int(text.strip())
        return level if level in (1, 2, 4) else None
    except ValueError:
        return None


def process_rss(pid):
    text = run_text(["ps", "-o", "rss=", "-p", str(pid)])
    try:
        return int(text.strip()) if text.strip() else None
    except ValueError:
        return None


def sample(pids):
    swap = parse_swapusage(run_text(["sysctl", "-n", "vm.swapusage"]))
    vm = parse_vm_stat(run_text(["vm_stat"]))
    pressure = parse_pressure(run_text(["memory_pressure"]))
    pressure["level"] = pressure_level()
    sensor_ready = (
        swap["usedMiB"] is not None
        and pressure["level"] in (1, 2, 4)
        and vm.get("Swapouts") is not None
    )
    return {
        "timestamp": dt.datetime.now(dt.timezone.utc).isoformat(timespec="milliseconds"),
        "sensorReady": sensor_ready,
        "failClosed": not sensor_ready,
        "swap": swap,
        "vmStat": vm,
        "pressure": pressure,
        "processRssKiB": {str(pid): process_rss(pid) for pid in pids}
    }


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--interval", type=float, default=1.0)
    parser.add_argument("--duration", type=float, default=60.0)
    parser.add_argument("--output", required=True)
    parser.add_argument("--pid", action="append", type=int, default=[])
    args = parser.parse_args()
    output = Path(args.output)
    output.parent.mkdir(parents=True, exist_ok=True)
    started = time.monotonic()
    with output.open("w", encoding="utf-8") as stream:
        while time.monotonic() - started < args.duration:
            stream.write(json.dumps(sample(args.pid), sort_keys=True) + "\n")
            stream.flush()
            time.sleep(args.interval)


if __name__ == "__main__":
    main()
