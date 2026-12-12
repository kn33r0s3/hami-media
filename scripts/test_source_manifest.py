#!/usr/bin/env python3

import json
import subprocess
import tempfile
import unittest
from pathlib import Path

SCRIPT = Path(__file__).with_name("source-manifest.py")
GITIGNORE = SCRIPT.parent.parent / ".gitignore"


class SourceManifestTest(unittest.TestCase):
    def test_build_artifacts_are_gitignored(self):
        with tempfile.TemporaryDirectory() as temporary_directory:
            root = Path(temporary_directory)
            subprocess.run(["git", "init", "-q", str(root)], check=True)
            (root / ".gitignore").write_bytes(GITIGNORE.read_bytes())
            (root / "hami-core").write_bytes(b"\x7fELF" + bytes(16))
            (root / "hami-media.test").write_bytes(b"\x7fELF" + bytes(16))
            for artifact in ("hami-core", "hami-media.test"):
                ignored = subprocess.run(
                    ["git", "-C", str(root), "check-ignore", "-q", artifact],
                    check=False,
                )
                self.assertEqual(ignored.returncode, 0, artifact)

    def test_manifest_skips_binaries_and_bytecode(self):
        with tempfile.TemporaryDirectory() as temporary_directory:
            root = Path(temporary_directory)
            subprocess.run(["git", "init", "-q", str(root)], check=True)
            (root / "example.go").write_text("package example\n")
            (root / "tool").write_bytes(b"\x7fELF" + bytes(16))
            (root / "hami-core").write_bytes(b"\xcf\xfa\xed\xfe" + bytes(16))
            (root / "__pycache__").mkdir()
            (root / "__pycache__" / "x.cpython-312.pyc").write_bytes(bytes(16))
            subprocess.run(["git", "-C", str(root), "add", "-f", "."], check=True)
            generate = subprocess.run(
                ["python3", str(SCRIPT), "--root", str(root)],
                capture_output=True,
                text=True,
            )
            self.assertEqual(generate.returncode, 0, generate.stderr)
            document = json.loads((root / "docs" / "source-manifest.json").read_text())
            self.assertEqual(sorted(document["files"]), ["example.go"])

    def test_manifest_skips_browser_result_outputs(self):
        with tempfile.TemporaryDirectory() as temporary_directory:
            root = Path(temporary_directory)
            subprocess.run(["git", "init", "-q", str(root)], check=True)
            (root / ".gitignore").write_bytes(GITIGNORE.read_bytes())
            (root / "test").mkdir()
            outputs = [
                root / "test" / "multiroom_browser_results-2099-01-01T00-00-00-000Z.json",
                root / "test" / "multiroom_browser_results.json",
            ]
            for output in outputs:
                output.write_text('{"pass":true}\n')
                subprocess.run(["git", "-C", str(root), "add", "-f", str(output.relative_to(root))], check=True)
            generate = subprocess.run(
                ["python3", str(SCRIPT), "--root", str(root)],
                capture_output=True,
                text=True,
            )
            self.assertEqual(generate.returncode, 0, generate.stderr)
            document = json.loads((root / "docs" / "source-manifest.json").read_text())
            for output in outputs:
                self.assertNotIn(output.relative_to(root).as_posix(), document["files"])

    def test_browser_harness_defaults_results_outside_test_directory(self):
        harness = (SCRIPT.parent.parent / "test" / "browser_e2e.mjs").read_text()
        self.assertIn("HAMI_E2E_RESULTS", harness)
        self.assertIn("mkdtempSync", harness)
        self.assertNotIn("|| `test/multiroom_browser_results-", harness)
        self.assertIn("const evalScript", harness)
        self.assertNotIn("try { await send('Page.bringToFront')", harness)

    def test_check_detects_source_changes(self):
        with tempfile.TemporaryDirectory() as temporary_directory:
            root = Path(temporary_directory)
            subprocess.run(["git", "init", "-q", str(root)], check=True)
            source = root / "example.go"
            source.write_text("package example\n")
            subprocess.run(["git", "-C", str(root), "add", "example.go"], check=True)
            generate = subprocess.run(
                ["python3", str(SCRIPT), "--root", str(root)],
                capture_output=True,
                text=True,
            )
            self.assertEqual(generate.returncode, 0, generate.stderr)
            check = subprocess.run(
                ["python3", str(SCRIPT), "--root", str(root), "--check"],
                capture_output=True,
                text=True,
            )
            self.assertEqual(check.returncode, 0, check.stderr)
            source.write_text("package example\n// changed\n")
            stale = subprocess.run(
                ["python3", str(SCRIPT), "--root", str(root), "--check"],
                capture_output=True,
                text=True,
            )
            self.assertEqual(stale.returncode, 1)


if __name__ == "__main__":
    unittest.main()
