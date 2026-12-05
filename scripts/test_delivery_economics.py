import importlib.util
import json
from pathlib import Path
import tempfile
import unittest


SCRIPT = Path(__file__).with_name("delivery-economics.py")
SPEC = importlib.util.spec_from_file_location("delivery_economics", SCRIPT)
delivery = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(delivery)


class DeliveryEconomicsRunnerTests(unittest.TestCase):
    def test_preflight_only_does_not_require_media_input(self):
        args = delivery.parse_args(["--preflight-only", "--out", "preflight-evidence"])
        self.assertTrue(args.preflight_only)
        self.assertIsNone(args.video)

    def test_viewer_steps_are_strictly_increasing_and_capped(self):
        self.assertEqual(delivery.parse_viewer_steps("1,2,8", 2), [1, 2, 8])
        for value in ("", "1,1", "4,2", "0", "501", "1,nope"):
            with self.subTest(value=value), self.assertRaises(ValueError):
                delivery.parse_viewer_steps(value, 1)
        with self.assertRaises(ValueError):
            delivery.parse_viewer_steps("500", 21)

    def test_high_load_requires_explicit_confirmation(self):
        delivery.validate_load_confirmation([1, 2, 8], 1, False)
        with self.assertRaises(ValueError):
            delivery.validate_load_confirmation([1, 2], 500, False)
        delivery.validate_load_confirmation([1, 2], 500, True)

    def test_host_network_delta_uses_real_interval_and_handles_resets(self):
        before = {
            "network_counters_observed_at_utc": "2026-12-04T10:00:00Z",
            "network_interfaces": [{
                "interface_id": "interface-01", "receive_bytes": 1000,
                "transmit_bytes": 2000, "status": "available",
            }],
        }
        after = {
            "network_counters_observed_at_utc": "2026-12-04T10:00:02Z",
            "network_interfaces": [{
                "interface_id": "interface-01", "receive_bytes": 3000,
                "transmit_bytes": 6000, "status": "available",
            }],
        }
        result = delivery.host_network_delta(before, after)
        self.assertEqual(result["status"], "available")
        self.assertEqual(result["interval_seconds"], 2)
        self.assertEqual(result["receive_bytes_per_second"], 1000)
        self.assertEqual(result["transmit_bytes_per_second"], 2000)
        self.assertEqual(result["scope"], "host-wide_non_loopback_interfaces_not_hami_only")

        reset = json.loads(json.dumps(after))
        reset["network_interfaces"][0]["transmit_bytes"] = 1500
        self.assertEqual(delivery.host_network_delta(before, reset)["status"], "unavailable")

    def test_trial_summary_keeps_missing_router_counters_unavailable(self):
        with tempfile.TemporaryDirectory() as temporary:
            path = Path(temporary) / "result.json"
            path.write_text(json.dumps({
                "evidence_type": "TEST",
                "rtp_queue_drops": 0,
                "viewers": [{
                    "rtp_received": {
                        "packets_received": 2,
                        "bytes_received": 100,
                        "rtp_datagram_bytes_received": 124,
                    },
                    "retransmitted_packets_received": 0,
                    "nack_recovery_packets_sent": 0,
                }],
            }), encoding="utf-8")
            summary = delivery.summarize_trial_result(path)
        self.assertEqual(summary["status"], "TEST")
        self.assertIsNone(summary["rtp_ingress_payload_bytes"])
        self.assertEqual(summary["router_counter_status"], "unavailable_not_reported_by_binary")
        self.assertEqual(summary["total_viewer_payload_bytes"], 100)


if __name__ == "__main__":
    unittest.main()
