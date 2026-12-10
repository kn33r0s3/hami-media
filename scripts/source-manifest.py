#!/usr/bin/env python3
"""Generate or check SHA-256 hashes for tracked source files."""

import argparse
import hashlib
import json
import subprocess
import sys
from pathlib import Path

MANIFEST_RELATIVE = Path("docs/source-manifest.json")
NATIVE_BINARY_MAGIC = (
    b"\x7fELF", b"\xfe\xed\xfa\xce", b"\xfe\xed\xfa\xcf",
    b"\xce\xfa\xed\xfe", b"\xcf\xfa\xed\xfe", b"\xca\xfe\xba\xbe", b"\xca\xfe\xba\xbf",
)


def is_generated_artifact(root: Path, path: Path) -> bool:
    if "__pycache__" in path.parts or path.suffix == ".pyc":
        return True
    if (
        len(path.parts) >= 2
        and path.parts[0] == "test"
        and path.suffix == ".json"
        and ("browser_results" in path.name or path.name.startswith("multiroom_browser_results"))
    ):
        return True
    try:
        with (root / path).open("rb") as handle:
            return handle.read(4).startswith(NATIVE_BINARY_MAGIC)
    except OSError:
        return False


def tracked_source_paths(root: Path) -> list[Path]:
    result = subprocess.run(
        ["git", "-C", str(root), "ls-files", "-z", "--cached", "--others", "--exclude-standard"],
        check=True,
        stdout=subprocess.PIPE,
    )
    paths = []
    for raw_path in result.stdout.split(b"\0"):
        if not raw_path:
            continue
        path = Path(raw_path.decode("utf-8"))
        if path == MANIFEST_RELATIVE or path.parts[0] == "results":
            continue
        if path.suffix == ".patch":
            continue
        if (root / path).is_file() and not is_generated_artifact(root, path):
            paths.append(path)
    return paths


def build_manifest(root: Path) -> bytes:
    files = {}
    for relative_path in tracked_source_paths(root):
        files[relative_path.as_posix()] = hashlib.sha256(
            (root / relative_path).read_bytes()
        ).hexdigest()
    document = {"schema": "hami-media-source-manifest/v1", "files": files}
    return (json.dumps(document, indent=2, sort_keys=True) + "\n").encode("utf-8")


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--root", type=Path, default=Path(__file__).resolve().parent.parent)
    parser.add_argument("--check", action="store_true")
    args = parser.parse_args()
    root = args.root.resolve()
    manifest_path = root / MANIFEST_RELATIVE
    try:
        expected = build_manifest(root)
    except (OSError, subprocess.CalledProcessError) as error:
        print(f"source manifest: {error}", file=sys.stderr)
        return 2
    if args.check:
        try:
            actual = manifest_path.read_bytes()
        except OSError as error:
            print(f"source manifest: cannot read {MANIFEST_RELATIVE}: {error}", file=sys.stderr)
            return 1
        if actual != expected:
            print("source manifest is stale", file=sys.stderr)
            try:
                actual_document = json.loads(actual)
                expected_document = json.loads(expected)
                actual_files = actual_document.get("files", {})
                expected_files = expected_document.get("files", {})
                if not isinstance(actual_files, dict) or not isinstance(expected_files, dict):
                    raise TypeError("manifest files must be objects")
                for path in sorted(expected_files.keys() - actual_files.keys()):
                    print(f"  missing entry: {path}", file=sys.stderr)
                for path in sorted(actual_files.keys() - expected_files.keys()):
                    print(f"  unexpected entry: {path}", file=sys.stderr)
                for path in sorted(actual_files.keys() & expected_files.keys()):
                    if actual_files[path] != expected_files[path]:
                        print(f"  hash mismatch: {path}", file=sys.stderr)
                if actual_document.get("schema") != expected_document.get("schema"):
                    print("  schema mismatch", file=sys.stderr)
            except (json.JSONDecodeError, AttributeError, TypeError):
                print("  existing manifest is not valid JSON with a files object", file=sys.stderr)
            return 1
        print("source manifest: PASS")
        return 0
    manifest_path.parent.mkdir(parents=True, exist_ok=True)
    manifest_path.write_bytes(expected)
    print(f"source manifest written: {MANIFEST_RELATIVE}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
