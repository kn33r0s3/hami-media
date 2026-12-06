#!/usr/bin/env python3

import subprocess
import tempfile
import unittest
from pathlib import Path

SCRIPT = Path(__file__).with_name("leak-scan.py")


class LeakScanTest(unittest.TestCase):
    def run_scan(self, root: Path) -> subprocess.CompletedProcess[str]:
        return subprocess.run(
            ["python3", str(SCRIPT), str(root)],
            capture_output=True,
            text=True,
        )

    def test_allows_only_the_exact_audit_location_note(self):
        with tempfile.TemporaryDirectory() as temporary_directory:
            root = Path(temporary_directory)
            docs = root / "docs"
            docs.mkdir()
            note = (
                "logs kept outside the repo in "
                + "~"
                + "/hami-evidence/audit-20261206/"
            )
            (docs / "fail-before-pass-after-register.md").write_text(note + "\n")

            result = self.run_scan(root)

            self.assertEqual(result.returncode, 0, result.stdout)
            self.assertIn("0 leak(s)", result.stdout)

    def test_other_hami_home_paths_remain_findings(self):
        with tempfile.TemporaryDirectory() as temporary_directory:
            root = Path(temporary_directory)
            note = "Evidence location: " + "~" + "/hami-results/streamer/\n"
            (root / "README.md").write_text(note)

            result = self.run_scan(root)

            self.assertEqual(result.returncode, 1)
            self.assertIn("README.md:1: home path (hami)", result.stdout)


if __name__ == "__main__":
    unittest.main()
