#!/usr/bin/env python3
"""Run a safety-gated, repeatable Hami SFU viewer-count sweep."""

import argparse
import datetime as dt
import hashlib
import json
import os
from pathlib import Path
import platform
import subprocess
import sys


ROOT = Path(__file__).resolve().parent.parent
LOAD_RUNNER = ROOT / "scripts" / "load-test.py"
HIGH_LOAD_VIEWERS = 1000


def sha256_file(path):
    digest = hashlib.sha256()
    with path.open("rb") as stream:
        for chunk in iter(lambda: stream.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def parse_viewer_steps(value, publishers):
    try:
        steps = [int(item.strip()) for item in value.split(",")]
    except ValueError as error:
        raise ValueError("--viewers must be a comma-separated list of positive integers") from error
    if not steps or any(step < 1 or step > 500 for step in steps):
        raise ValueError("each --viewers step must be between 1 and 500 viewers per publisher")
    if steps != sorted(set(steps)):
        raise ValueError("--viewers steps must be strictly increasing with no duplicates")
    if any(step * publishers > 10_000 for step in steps):
        raise ValueError("a viewer step exceeds the load runner's 10,000 simulated-viewer cap")
    return steps


def validate_load_confirmation(steps, publishers, confirmed):
    if not confirmed and any(step * publishers >= HIGH_LOAD_VIEWERS for step in steps):
        raise ValueError(
            f"a viewer step reaches {HIGH_LOAD_VIEWERS} simulated viewers; "
            "re-run with --yes after checking host capacity"
        )


def parse_args(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--video", help="raw Annex-B H.264 media file")
    parser.add_argument("--frame-rate", type=float, default=30)
    parser.add_argument("--publishers", type=int, default=1)
    parser.add_argument("--viewers", default="1,2,4,8",
                        help="increasing viewers per publisher; default: 1,2,4,8")
    parser.add_argument("--duration", default="10s")
    parser.add_argument("--interval", default="5s",
                        help="Core host observation interval around the experiment (Go duration)")
    parser.add_argument("--out", type=Path, required=True,
                        help="new evidence directory; existing directories are never overwritten")
    parser.add_argument("--binary", type=Path,
                        help="use an existing hami-media binary instead of building")
    parser.add_argument("--preflight-only", action="store_true",
                        help="record host admission evidence without running a media trial")
    parser.add_argument("--yes", action="store_true",
                        help="confirm simulated load trials with 1,000 or more viewers")
    return parser.parse_args(argv)


def git_value(*args):
    result = subprocess.run(
        ["git", "-C", str(ROOT), *args],
        capture_output=True, text=True, check=True,
    )
    return result.stdout.strip()


def host_identity():
    model = platform.processor() or None
    model_error = None
    if sys.platform == "darwin":
        try:
            model = subprocess.run(
                ["sysctl", "-n", "hw.model"], capture_output=True, text=True,
                check=True, timeout=3,
            ).stdout.strip() or model
        except (OSError, subprocess.SubprocessError) as error:
            model_error = str(error)
    return {
        "os": platform.system(),
        "os_release": platform.release(),
        "architecture": platform.machine(),
        "logical_cpu_count": os.cpu_count(),
        "cpu_model": model,
        "cpu_model_unavailable_reason": model_error,
    }


def record_host_observation(binary, out, label, interval):
    evidence_path = out / f"host-{label}.json"
    ledger_path = out / "knowledge.jsonl"
    command = [
        str(binary), "core", "observe", "-count", "1",
        "-interval", interval, "-store", str(ledger_path),
    ]
    result = subprocess.run(command, cwd=ROOT, capture_output=True, text=True, check=False)
    evidence_path.write_text(result.stdout, encoding="utf-8")
    if result.returncode != 0:
        return {
            "status": "blocked",
            "command": command,
            "return_code": result.returncode,
            "evidence": evidence_path.name,
            "error": result.stderr[-4000:],
        }, None
    try:
        observation = json.loads(result.stdout)
    except json.JSONDecodeError as error:
        return {
            "status": "blocked",
            "command": command,
            "return_code": result.returncode,
            "evidence": evidence_path.name,
            "error": f"Core observation output was not valid JSON: {error}",
        }, None
    assessment = observation.get("resource_assessment") or {}
    gate = assessment.get("existing_media_gate", "unknown")
    return {
        "status": "pass" if gate == "meets_observed_existing_gates" else "blocked",
        "command": command,
        "evidence": evidence_path.name,
        "observed_at_utc": observation.get("observed_at_utc"),
        "existing_media_gate": gate,
        "resource_assessment": assessment,
    }, observation


def host_network_delta(before, after):
    unavailable = {
        "status": "unavailable",
        "reason": "one or both host observations lack a valid interface-counter set",
        "scope": "host-wide_non_loopback_interfaces_not_hami_only",
    }
    if not before or not after:
        return unavailable
    before_interfaces = {
        row.get("interface_id"): row
        for row in before.get("network_interfaces", [])
        if row.get("interface_id") and row.get("status") == "available"
    }
    after_interfaces = {
        row.get("interface_id"): row
        for row in after.get("network_interfaces", [])
        if row.get("interface_id") and row.get("status") == "available"
    }
    if not before_interfaces or set(before_interfaces) != set(after_interfaces):
        return {**unavailable, "reason": "interface counters missing or interface set changed"}
    received_delta = 0
    transmitted_delta = 0
    for interface_id, current in after_interfaces.items():
        prior = before_interfaces[interface_id]
        receive_before = prior.get("receive_bytes")
        receive_after = current.get("receive_bytes")
        transmit_before = prior.get("transmit_bytes")
        transmit_after = current.get("transmit_bytes")
        if not all(isinstance(value, int) and value >= 0 for value in (
            receive_before, receive_after, transmit_before, transmit_after,
        )):
            return {**unavailable, "reason": "invalid interface counter"}
        if receive_after < receive_before or transmit_after < transmit_before:
            return {**unavailable, "reason": "interface counter reset or rollover"}
        received_delta += receive_after - receive_before
        transmitted_delta += transmit_after - transmit_before
    before_at = before.get("network_counters_observed_at_utc")
    after_at = after.get("network_counters_observed_at_utc")
    try:
        before_time = dt.datetime.fromisoformat(before_at.replace("Z", "+00:00"))
        after_time = dt.datetime.fromisoformat(after_at.replace("Z", "+00:00"))
        seconds = (after_time - before_time).total_seconds()
    except (AttributeError, TypeError, ValueError):
        return {**unavailable, "reason": "host counter timestamps are missing or invalid"}
    if seconds <= 0:
        return {**unavailable, "reason": "host counter interval did not advance"}
    return {
        "status": "available",
        "interval_seconds": seconds,
        "receive_bytes": received_delta,
        "transmit_bytes": transmitted_delta,
        "receive_bytes_per_second": received_delta / seconds,
        "transmit_bytes_per_second": transmitted_delta / seconds,
        "scope": "host-wide_non_loopback_interfaces_not_hami_only",
        "limitations": [
            "The host counters include unrelated processes.",
            "Loopback is excluded; the local SFU load test may not use physical interfaces.",
            "Anonymous interface slots cannot identify a device replaced under the same slot.",
        ],
    }


def summarize_trial_result(path):
    try:
        result = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, json.JSONDecodeError):
        return {"status": "unavailable", "reason": "runner result is missing or invalid JSON"}
    if not isinstance(result, dict):
        return {"status": "unavailable", "reason": "runner result is not a JSON object"}
    viewers = result.get("viewers")
    if not isinstance(viewers, list):
        viewers = []
    received_payload_bytes = []
    received_rtp_bytes = []
    received_packets = []
    for viewer in viewers:
        received = viewer.get("rtp_received", {}) if isinstance(viewer, dict) else {}
        if isinstance(received.get("bytes_received"), int):
            received_payload_bytes.append(received["bytes_received"])
        if isinstance(received.get("rtp_datagram_bytes_received"), int):
            received_rtp_bytes.append(received["rtp_datagram_bytes_received"])
        if isinstance(received.get("packets_received"), int):
            received_packets.append(received["packets_received"])
    counters_status = result.get("rtp_byte_counters_status", "unavailable_not_reported_by_binary")
    counters_available = str(counters_status).startswith("available")
    return {
        "status": result.get("evidence_type", result.get("status", "unknown")),
        "router_counter_status": counters_status,
        "rtp_ingress_packets": result.get("rtp_ingress_packets") if counters_available else None,
        "rtp_ingress_payload_bytes": result.get("rtp_ingress_payload_bytes") if counters_available else None,
        "rtp_forwarded_packets": result.get("rtp_forwarded_packets") if counters_available else None,
        "rtp_forwarded_payload_bytes": result.get("rtp_forwarded_payload_bytes") if counters_available else None,
        "rtp_queue_depth_at_sample": result.get("rtp_queue_depth") if counters_available else None,
        "rtp_queue_drops": result.get("rtp_queue_drops"),
        "total_viewer_payload_bytes": sum(received_payload_bytes) if len(received_payload_bytes) == len(viewers) else None,
        "total_viewer_rtp_datagram_bytes": sum(received_rtp_bytes) if len(received_rtp_bytes) == len(viewers) else None,
        "total_viewer_packets": sum(received_packets) if len(received_packets) == len(viewers) else None,
        "per_viewer_received": [
            {
                "packets": viewer.get("rtp_received", {}).get("packets_received"),
                "payload_bytes": viewer.get("rtp_received", {}).get("bytes_received"),
                "rtp_datagram_bytes": viewer.get("rtp_received", {}).get("rtp_datagram_bytes_received"),
                "retransmitted_packets": viewer.get("retransmitted_packets_received"),
                "nack_packets_sent": viewer.get("nack_recovery_packets_sent"),
                "latency": viewer.get("latency"),
            }
            for viewer in viewers if isinstance(viewer, dict)
        ],
        "cleanup_verified": result.get("cleanup_verified"),
        "host_preflight": result.get("host_preflight"),
        "process_usage": result.get("process_usage"),
        "process_usage_error": result.get("process_usage_error"),
        "forwarding_errors": result.get("forwarding_errors"),
    }


def invoke_load_trial(binary, video, args, out, tier, viewers):
    trial_out = out / f"trial-{tier:02d}-{viewers}-viewers"
    command = [
        sys.executable, str(LOAD_RUNNER),
        "--video", str(video),
        "--frame-rate", str(args.frame_rate),
        "--publishers", str(args.publishers),
        "--viewers-per-publisher", str(viewers),
        "--duration", args.duration,
        "--binary", str(binary),
        "--out", str(trial_out),
    ]
    if args.yes:
        command.append("--yes")
    result = subprocess.run(command, cwd=ROOT, check=False)
    manifest_path = trial_out / "run.json"
    trial_manifest = None
    if manifest_path.is_file():
        try:
            trial_manifest = json.loads(manifest_path.read_text(encoding="utf-8"))
        except json.JSONDecodeError:
            trial_manifest = {"status": "invalid_runner_manifest"}
    return {
        "phase": "active_stream_baseline" if tier == 1 else "increasing_viewer_load",
        "viewer_step": tier,
        "publishers": args.publishers,
        "viewers_per_publisher": viewers,
        "total_simulated_viewers": args.publishers * viewers,
        "duration": args.duration,
        "status": "pass" if result.returncode == 0 else "failed_or_safety_stopped",
        "return_code": result.returncode,
        "command": command,
        "runner_manifest": str(manifest_path.relative_to(out)) if manifest_path.exists() else None,
        "runner_result": str((trial_out / "result.json").relative_to(out))
        if (trial_out / "result.json").exists() else None,
        "runner_manifest_summary": trial_manifest,
        "measured_result_summary": summarize_trial_result(trial_out / "result.json"),
    }


def main(argv=None):
    args = parse_args(argv)
    video = Path(args.video).expanduser().resolve() if args.video else None
    out = args.out.expanduser().resolve()
    try:
        viewers = parse_viewer_steps(args.viewers, args.publishers)
        validate_load_confirmation(viewers, args.publishers, args.yes)
    except ValueError as error:
        print(f"delivery-economics: {error}", file=sys.stderr)
        return 2
    if not args.preflight_only and video is None:
        print("delivery-economics: --video is required unless --preflight-only is set", file=sys.stderr)
        return 2
    if video is not None and (not video.is_file() or video.stat().st_size == 0):
        print(f"delivery-economics: video file does not exist or is empty: {video}", file=sys.stderr)
        return 2
    if args.publishers < 1 or args.publishers > 3000:
        print("delivery-economics: --publishers must be between 1 and 3000", file=sys.stderr)
        return 2
    if out.exists():
        print(f"delivery-economics: refusing to overwrite evidence directory: {out}", file=sys.stderr)
        return 2

    out.mkdir(parents=True)
    started = dt.datetime.now(dt.timezone.utc).isoformat(timespec="seconds")
    report = {
        "schema": "hami-delivery-economics-experiment/v1",
        "status": "setup",
        "started_at_utc": started,
        "finished_at_utc": None,
        "source_commit": git_value("rev-parse", "HEAD"),
        "source_branch": git_value("branch", "--show-current"),
        "source_worktree_status": git_value("status", "--short"),
        "host": host_identity(),
        "build": {
            "flags": ["-trimpath"],
            "binary_sha256": None,
            "main_go_sha256": sha256_file(ROOT / "main.go"),
            "core_observer_sha256": sha256_file(ROOT / "internal" / "hamicore" / "delivery.go"),
            "experiment_runner_sha256": sha256_file(Path(__file__).resolve()),
        },
        "input": {
            "video_name": video.name if video else None,
            "video_sha256": sha256_file(video) if video else None,
            "frame_rate_fps": args.frame_rate if video else None,
        },
        "configuration": {
            "publishers": args.publishers,
            "viewers_per_publisher": viewers,
            "duration_per_trial": args.duration,
            "host_observation_interval": args.interval,
            "evidence_class": "REAL" if args.preflight_only else "TEST",
            "transport_scope": (
                "host-only preflight; no media experiment"
                if args.preflight_only else
                "local simulated WebRTC peers; not physical devices or Internet traffic"
            ),
            "mode": "preflight_only" if args.preflight_only else "media_trials",
        },
        "phases": [],
        "limitations": [
            "Each load tier is a separate local SFU process, not a single server whose viewers are added progressively.",
            "The final one-viewer recheck is a fresh process after prior cleanup, not same-process recovery while viewers disconnect.",
            "Host interface counters are aggregate host traffic; they do not isolate Hami or establish physical AP airtime.",
            "The existing load runner's receiver packet/frame, NACK/retransmission, queue/drop, measured latency, CPU, and memory evidence remains in each raw result.json; direct physical packet loss is not measured.",
            "The test does not compare LiveKit; a separate matched deployment is required.",
        ],
    }
    if args.preflight_only:
        report["limitations"].append("Preflight-only mode runs no media, browser, or load experiment.")
    binary = args.binary.expanduser().resolve() if args.binary else out / "hami-media"
    try:
        if args.binary:
            if not binary.is_file() or not os.access(binary, os.X_OK):
                raise ValueError(f"--binary is not executable: {binary}")
        else:
            build_command = ["go", "build", "-trimpath", "-o", str(binary), "."]
            build = subprocess.run(build_command, cwd=ROOT, capture_output=True, text=True, check=False)
            (out / "build.log").write_text(build.stdout + build.stderr, encoding="utf-8")
            if build.returncode != 0:
                raise RuntimeError(f"build failed with exit code {build.returncode}; see build.log")
        report["build"]["binary_sha256"] = sha256_file(binary)
        report["build"]["configuration"] = subprocess.run(
            ["go", "env", "GOOS", "GOARCH", "CGO_ENABLED"],
            cwd=ROOT, capture_output=True, text=True, check=True,
        ).stdout.splitlines()

        idle, _ = record_host_observation(binary, out, "idle-baseline", args.interval)
        report["phases"].append({"phase": "idle_host_baseline", **idle})
        if args.preflight_only:
            if idle["status"] == "pass":
                report["status"] = "preflight_passed_no_load"
            else:
                report["status"] = "blocked"
                report["blocked_reason"] = "fresh Core host preflight did not meet the existing media admission gates"
        elif idle["status"] != "pass":
            report["status"] = "blocked"
            report["blocked_reason"] = "fresh Core host preflight did not meet the existing media admission gates"
        else:
            for tier, viewers_per_publisher in enumerate(viewers, start=1):
                preflight, before_observation = record_host_observation(
                    binary, out, f"preflight-{tier:02d}", args.interval,
                )
                report["phases"].append({"phase": "pre_trial_host_preflight", "viewer_step": tier, **preflight})
                if preflight["status"] != "pass":
                    report["status"] = "blocked"
                    report["blocked_reason"] = f"host admission failed before viewer step {tier}"
                    break
                trial = invoke_load_trial(binary, video, args, out, tier, viewers_per_publisher)
                postflight, after = record_host_observation(binary, out, f"post-trial-{tier:02d}", args.interval)
                trial["host_network_interval"] = host_network_delta(before_observation, after)
                report["phases"].append(trial)
                report["phases"].append({"phase": "post_trial_host_observation", "viewer_step": tier, **postflight})
                if trial["status"] != "pass":
                    report["status"] = "failed_or_safety_stopped"
                    report["blocked_reason"] = f"load runner stopped at viewer step {tier}"
                    break
                if postflight["status"] != "pass":
                    report["status"] = "blocked"
                    report["blocked_reason"] = f"host admission failed after viewer step {tier}"
                    break
            else:
                recovery_preflight, before_recovery = record_host_observation(binary, out, "recovery-preflight", args.interval)
                report["phases"].append({"phase": "recovery_host_preflight", **recovery_preflight})
                if recovery_preflight["status"] == "pass":
                    recovery = invoke_load_trial(binary, video, args, out, len(viewers) + 1, viewers[0])
                    recovery["phase"] = "post_disconnect_fresh_process_recheck"
                    recovery_postflight, after_recovery = record_host_observation(binary, out, "recovery-postflight", args.interval)
                    recovery["host_network_interval"] = host_network_delta(before_recovery, after_recovery)
                    report["phases"].append(recovery)
                    report["phases"].append({"phase": "recovery_post_trial_host_observation", **recovery_postflight})
                    if recovery_postflight["status"] != "pass":
                        report["status"] = "blocked"
                        report["blocked_reason"] = "host admission failed after the post-load recheck"
                    else:
                        report["status"] = "completed" if recovery["status"] == "pass" else "failed_or_safety_stopped"
                else:
                    report["status"] = "blocked"
                    report["blocked_reason"] = "host admission failed before the post-load recheck"
    except (OSError, subprocess.SubprocessError, ValueError, RuntimeError) as error:
        report["status"] = "setup_failed"
        report["error"] = str(error)

    report["finished_at_utc"] = dt.datetime.now(dt.timezone.utc).isoformat(timespec="seconds")
    report_path = out / "report.json"
    report_path.write_text(json.dumps(report, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    print(f"Experiment status: {report['status']}")
    print(f"Evidence report: {report_path}")
    if report["status"] == "blocked":
        return 3
    if report["status"] not in ("completed", "preflight_passed_no_load"):
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
