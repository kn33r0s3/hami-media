import argparse
import importlib.util
import os
from pathlib import Path
import platform
import subprocess
import sys
import tempfile
import time
import unittest
from unittest import mock

SCRIPT = Path(__file__).resolve().parent / "linux-cpu-experiment.py"
sys.dont_write_bytecode = True
SPEC = importlib.util.spec_from_file_location("linux_cpu_experiment", SCRIPT)
experiment = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(experiment)


def sample(uptime, ticks, busy, datagrams):
    stat = "S " + " ".join(["0"] * 10 + [str(ticks), "0"] + ["0"] * 10)
    return {"ticks": "100", "cores": "4", "uptime": str(uptime), "stat": stat, "host": f"{busy} 0 0 9000 50 0 0 0",
            "VmRSS": "2048", "VmHWM": "4096", "udp_out": str(datagrams)}


def record(**changes):
    return {"viewers": 10, "server": "hami", "server_cpu_pct_core": 20.0, "generator_cpu_pct_core": 30.0,
            "pacing_slip_ms_max": 2.0, "unknown_payloads": 0, "other_cpu_share": 0.01, "invalid_reasons": [], **changes}


class LinuxCPUExperimentTests(unittest.TestCase):
    def test_schedule_runs_every_pair_and_alternates_the_first_server(self):
        plan = experiment.schedule([10, 50, 150], 3)
        self.assertEqual(len(set(plan)), 18)
        firsts = [plan[index][2] for index in range(0, len(plan), 2)]
        self.assertEqual({firsts.count(server) for server in experiment.SERVERS}, {4, 5})

    def test_server_usage_comes_from_the_server_clock_and_counters(self):
        usage = experiment.server_usage(sample(100, 500, 1000, 7000), sample(110, 700, 1240, 17000))
        self.assertAlmostEqual(usage["server_cpu_pct_core"], 20.0)
        self.assertAlmostEqual(usage["server_cpu_us_per_datagram"], 200.0)
        self.assertAlmostEqual(usage["other_cpu_share"], 0.01)
        self.assertEqual(usage["server_rss_mib"], 2.0)
        self.assertIsNone(experiment.server_usage({}, {}))

    def test_unreliable_runs_are_marked_and_kept_out_of_medians(self):
        self.assertEqual(experiment.invalid_reasons(record(), 4), [])
        for change in ({"server_cpu_pct_core": None}, {"generator_cpu_pct_core": 281.0}, {"pacing_slip_ms_max": 21.0},
                       {"unknown_payloads": 1}, {"other_cpu_share": 0.2}):
            self.assertEqual(len(experiment.invalid_reasons(record(**change), 4)), 1, change)
        row, = experiment.summarize([record(), record(server_cpu_pct_core=900.0, invalid_reasons=["bad"])])
        self.assertEqual((row["valid_runs"], row["invalid_runs"]), (1, 1))
        self.assertEqual(row["server_cpu_pct_core"]["median"], 20.0)

    def test_only_two_linux_machines_count_as_evidence(self):
        linux = {"system": "Linux", "boot": "a"}
        measured, smoke = argparse.Namespace(smoke=False), argparse.Namespace(smoke=True)
        self.assertIn("separate load generator", experiment.check_hosts(measured, linux, {"boot": "b"}))
        for server, generator in ((linux, linux), ({"system": "Darwin", "boot": "unknown"}, linux)):
            with self.assertRaises(experiment.ExperimentError):
                experiment.check_hosts(measured, server, generator)
        self.assertTrue(experiment.check_hosts(smoke, linux, linux).startswith("NONE"))

    def test_remote_server_starts_without_the_secret_in_its_arguments(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            (root / "ssh").write_text('#!/bin/sh\nfor last; do :; done\nexec sh -c "$last"\n')  # runs the remote command here
            (root / "fake server").write_text(
                '#!/bin/sh\necho "args $*"\necho "key $HAMI_SFU_HMAC_KEY$LIVEKIT_KEYS"\necho "ip $HAMI_SFU_ICE_PUBLIC_IP private=$HAMI_SFU_ICE_PRIVATE_NETWORK"\nexec sleep 30\n')
            for name in ("ssh", "fake server"):
                (root / name).chmod(0o755)
            options = argparse.Namespace(smoke=False, bind=None, server_ip="203.0.113.10", port=8190)
            with mock.patch.dict(os.environ, {"PATH": f"{root}:{os.environ['PATH']}"}):
                host = experiment.Host("lab")
                self.assertEqual(host.run('printf "%s|" "$@"', "a b", "it's"), "a b|it's|")
                for server in experiment.SERVERS:
                    log = root / f"{server} run.log"
                    pid = experiment.start_server(host, options, server, str(root / "fake server"), str(log), "s3cret")
                    host.run(experiment.STOP, pid)
                    time.sleep(0.1)
                    self.assertNotEqual(subprocess.run(["kill", "-0", str(pid)], capture_output=True).returncode, 0)
                    lines = log.read_text().splitlines()
                    self.assertNotIn("s3cret", lines[0])
                    self.assertIn("s3cret", lines[1])
                self.assertIn("ip 203.0.113.10 private=\n", (root / "hami run.log").read_text())
                options.server_ip = "192.168.1.10"  # a LAN address needs the server's explicit opt-in
                log = root / "hami lan.log"
                host.run(experiment.STOP, experiment.start_server(host, options, "hami", str(root / "fake server"), str(log), "s3cret"))
                self.assertIn("ip 192.168.1.10 private=true\n", log.read_text())

    def test_measured_experiment_requires_livekit_and_three_runs(self):
        with tempfile.NamedTemporaryFile() as clip:
            base = ["--clip", clip.name, "--server-ssh", "lab", "--server-ip", "203.0.113.10"]
            for extra in ([], ["--livekit-bin", "/x", "--runs", "2"], ["--livekit-bin", "/x", "--smoke"]):
                with self.assertRaises(SystemExit), mock.patch("sys.stderr"):
                    experiment.parse_args(base + extra)
            self.assertEqual(experiment.parse_args([*base, "--livekit-bin", "/x"]).viewers, [10, 50, 150])
            for address in ("lab-pc.lan", "fd12::1", "192.168.1.0/24"):
                with self.assertRaises(SystemExit), mock.patch("sys.stderr"):
                    experiment.parse_args([*base[:-1], address, "--livekit-bin", "/x"])

    @unittest.skipUnless(platform.system() == "Linux", "reads the real /proc")
    def test_sample_reads_this_linux_kernel(self):
        read = lambda: experiment.parse_pairs(experiment.Host(None).run(experiment.SAMPLE, os.getpid()))
        before = read()
        deadline = time.process_time() + 0.3
        while time.process_time() < deadline:
            pass
        usage = experiment.server_usage(before, read())
        self.assertGreater(usage["server_cpu_pct_core"], 10)
        self.assertGreater(usage["server_rss_mib"], 1)


if __name__ == "__main__":
    unittest.main()
