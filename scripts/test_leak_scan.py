#!/usr/bin/env python3
"""Tests of the leak scan: keys and private files that Git would take."""
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

SCAN = Path(__file__).with_name("leak-scan.py")
KEY = "3f9a" * 16  # looks like a real key, and is none


class LeakScan(unittest.TestCase):
    def setUp(self):
        self.folder = tempfile.TemporaryDirectory()
        self.root = Path(self.folder.name)
        subprocess.run(["git", "init", "-q", str(self.root)], check=True)

    def tearDown(self):
        self.folder.cleanup()

    def scan(self, **files):
        for name, text in files.items():
            path = self.root / name.replace("__", "/").replace("_dot_", ".")
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(text)
        result = subprocess.run([sys.executable, str(SCAN), str(self.root)], capture_output=True, text=True, check=False)
        return result.returncode, result.stdout

    def test_a_filled_settings_file_is_a_leak(self):
        code, output = self.scan(app___dot_env="HAMI_ADMIN_KEY=" + KEY)
        self.assertEqual(code, 1)
        self.assertIn("app/.env: a settings, key or database file", output)
        self.assertNotIn(KEY, output)

    def test_a_key_is_found_in_every_type_of_file(self):
        for name, text in {
            "page_dot_js": f"const x = {{HAMI_ADMIN_KEY: '{KEY}'}}",
            "x_dot_env_dot_example": f"HAMI_SFU_HMAC_KEY={KEY}",
            "unit_dot_service": f'Environment="HAMI_SFU_TURN_REST_SECRET={KEY}"',
        }.items():
            with self.subTest(name):
                self.setUp()
                code, output = self.scan(**{name: text})
                self.assertEqual(code, 1, output)
                self.assertIn("a Hami key with its value", output)
                self.assertNotIn(KEY, output)

    def test_signing_keys_and_databases_are_leaks(self):
        for name in ("release_dot_jks", "live_dot_sqlite"):
            with self.subTest(name):
                self.setUp()
                self.assertEqual(self.scan(**{name: "x"})[0], 1)

    def test_examples_and_ignored_files_are_fine(self):
        code, output = self.scan(
            _dot_gitignore="_dot_env\n".replace("_dot_", "."), _dot_env="HAMI_ADMIN_KEY=" + KEY,
            _dot_env_dot_example="HAMI_ADMIN_KEY=REPLACE_WITH_A_LONG_RANDOM_SECRET\nHAMI_SFU_HMAC_KEY=\n",
            run_dot_sh='HAMI_ADMIN_KEY="$(openssl rand -hex 32)"\n',
        )
        self.assertEqual(code, 0, output)


if __name__ == "__main__":
    unittest.main()
