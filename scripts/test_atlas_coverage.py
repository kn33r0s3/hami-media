#!/usr/bin/env python3

import subprocess
import tempfile
import unittest
from pathlib import Path


SCRIPT = Path(__file__).with_name("atlas-coverage.py")
ATLAS = Path("docs/current-code-architecture-atlas")
PIN = "a" * 40
CHAPTERS = [
    f"{number:02d}-chapter-{number}.md"
    for number in range(1, 14)
]


def create_repository(root: Path) -> None:
    subprocess.run(["git", "init", "-q", str(root)], check=True)
    readme_lines = [
        "# Atlas",
        f"**Source snapshot:** `{PIN}`",
        "",
        "## Chapters",
    ]
    readme_lines.extend(
        f"{number}. [Chapter {number}]({chapter})"
        for number, chapter in enumerate(CHAPTERS, start=1)
    )
    (root / ATLAS).mkdir(parents=True)
    (root / ATLAS / "README.md").write_text(
        "\n".join(readme_lines) + "\n", encoding="utf-8"
    )
    for chapter in CHAPTERS:
        (root / ATLAS / chapter).write_text(f"# {chapter}\n", encoding="utf-8")
    subprocess.run(
        ["git", "-C", str(root), "add", "."],
        check=True,
    )
    subprocess.run(
        [
            "git",
            "-C",
            str(root),
            "-c",
            "user.name=Atlas test",
            "-c",
            "user.email=atlas-test@example.invalid",
            "commit",
            "-q",
            "-m",
            "atlas fixture",
        ],
        check=True,
    )


class AtlasCoverageTest(unittest.TestCase):
    def run_checker(self, root: Path) -> subprocess.CompletedProcess[str]:
        return subprocess.run(
            ["python3", str(SCRIPT), "--root", str(root)],
            capture_output=True,
            text=True,
        )

    def test_warns_for_stale_pin_without_failing_coverage(self):
        with tempfile.TemporaryDirectory() as temporary_directory:
            root = Path(temporary_directory)
            create_repository(root)

            result = self.run_checker(root)

            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertIn("atlas coverage: PASS (13 chapters", result.stdout)
            self.assertIn(
                "WARNING: architecture atlas source pin is stale",
                result.stderr,
            )

    def test_fails_when_a_local_atlas_link_is_missing(self):
        with tempfile.TemporaryDirectory() as temporary_directory:
            root = Path(temporary_directory)
            create_repository(root)
            chapter = root / ATLAS / CHAPTERS[0]
            chapter.write_text(
                f"# {CHAPTERS[0]}\n[missing](missing.md)\n",
                encoding="utf-8",
            )

            result = self.run_checker(root)

            self.assertEqual(result.returncode, 1)
            self.assertIn("missing local link target missing.md", result.stderr)

    def test_fails_when_a_linked_chapter_is_missing(self):
        with tempfile.TemporaryDirectory() as temporary_directory:
            root = Path(temporary_directory)
            create_repository(root)
            (root / ATLAS / CHAPTERS[0]).unlink()

            result = self.run_checker(root)

            self.assertEqual(result.returncode, 1)
            self.assertIn("missing atlas chapter", result.stderr)

    def test_fails_when_a_go_test_declaration_is_missing_from_atlas(self):
        with tempfile.TemporaryDirectory() as temporary_directory:
            root = Path(temporary_directory)
            create_repository(root)
            (root / "example_test.go").write_text(
                "package example\n\nfunc TestNewAtlasGate(t *testing.T) {}\n",
                encoding="utf-8",
            )

            result = self.run_checker(root)

            self.assertEqual(result.returncode, 1)
            self.assertIn(
                "test inventory missing declaration TestNewAtlasGate",
                result.stderr,
            )


if __name__ == "__main__":
    unittest.main()
