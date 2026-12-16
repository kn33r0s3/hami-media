import importlib.util
import sys
import unittest
from pathlib import Path

sensor_path = Path(__file__).resolve().parent / "memory-gate-sensor.py"
sensor_spec = importlib.util.spec_from_file_location("memory_gate_sensor", sensor_path)
sensor_module = importlib.util.module_from_spec(sensor_spec)
sensor_spec.loader.exec_module(sensor_module)
parse_swapusage = sensor_module.parse_swapusage
parse_vm_stat = sensor_module.parse_vm_stat
parse_pressure = sensor_module.parse_pressure


class MemoryGateSensorTest(unittest.TestCase):
    def test_parse_swapusage_mebibytes(self):
        parsed = parse_swapusage("vm.swapusage: total = 3072.00M  used = 1948.50M")
        self.assertEqual(parsed["totalMiB"], 3072.0)
        self.assertEqual(parsed["usedMiB"], 1948.5)

    def test_parse_vm_stat_counters(self):
        parsed = parse_vm_stat(
            "Mach Virtual Memory Statistics: (page size of 16384 bytes)\n"
            "Pages free: 45954.\n"
            "Pages occupied by compressor: 100.\n"
            "Pageouts: 733533.\n"
            "Swapouts: 5700379.\n"
        )
        self.assertEqual(parsed["pageSizeBytes"], 16384)
        self.assertEqual(parsed["Pages free"], 45954)
        self.assertEqual(parsed["Pages occupied by compressor"], 100)
        self.assertEqual(parsed["Pageouts"], 733533)
        self.assertEqual(parsed["Swapouts"], 5700379)

    def test_parse_pressure_free_percent(self):
        parsed = parse_pressure("The system has 25769803776 (1572864 pages with a page size of 16384).\n"
                                "Stats:\nPages free: 45954\nSystem-wide memory free percentage: 81%\n")
        self.assertEqual(parsed["freePercent"], 81)


if __name__ == "__main__":
    unittest.main()
