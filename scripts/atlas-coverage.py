#!/usr/bin/env python3
"""Check architecture-atlas chapter coverage and report a stale source pin."""

import argparse
import re
import subprocess
import sys
from pathlib import Path
from typing import Optional
from urllib.parse import unquote, urlsplit


ATLAS_RELATIVE = Path("docs/current-code-architecture-atlas")
PIN_PATTERN = re.compile(
    r"^\*\*Source snapshot:\*\*\s+`([0-9a-f]{40})`[ \t]*$",
    re.MULTILINE,
)
CHAPTER_ITEM_PATTERN = re.compile(r"^\s*(\d+)\.\s+\[([^\]]+)\]\(([^)]+)\)\s*$", re.MULTILINE)
MARKDOWN_LINK_PATTERN = re.compile(r"(?<!!) \[[^\]]+\]\(([^)]+)\)", re.VERBOSE)
CHAPTER_SECTION_PATTERN = re.compile(
    r"^## Chapters\s*$([\s\S]*?)(?=^## |\Z)", re.MULTILINE
)
CHAPTER_FILE_PATTERN = re.compile(r"^\d{2}-.+\.md$")
EXPECTED_CHAPTERS = 13


def _link_target(raw_target: str) -> str:
    target = raw_target.strip()
    if target.startswith("<") and ">" in target:
        return target[1 : target.index(">")]
    return target.split(maxsplit=1)[0]


def _local_link_path(source: Path, raw_target: str) -> Optional[Path]:
    parsed = urlsplit(_link_target(raw_target))
    if parsed.scheme or parsed.netloc or not parsed.path:
        return None

    destination = (source.parent / unquote(parsed.path)).resolve()
    return destination


def _check_chapter_index(root: Path, readme: Path) -> tuple[list[Path], list[str]]:
    errors: list[str] = []
    content = readme.read_text(encoding="utf-8")
    match = CHAPTER_SECTION_PATTERN.search(content)
    if not match:
        return [], [f"{readme.relative_to(root)}: missing '## Chapters' section"]

    entries = list(CHAPTER_ITEM_PATTERN.finditer(match.group(1)))
    if len(entries) != EXPECTED_CHAPTERS:
        errors.append(
            f"{readme.relative_to(root)}: expected {EXPECTED_CHAPTERS} numbered chapters, "
            f"found {len(entries)}"
        )

    listed: list[Path] = []
    for expected_number, entry in enumerate(entries, start=1):
        number, _, raw_target = entry.groups()
        target = _link_target(raw_target)
        parsed = urlsplit(target)
        chapter = Path(unquote(parsed.path))
        if parsed.scheme or parsed.netloc or chapter.parent != Path("."):
            errors.append(f"{readme.relative_to(root)}: chapter link must be local: {target}")
            continue
        if number != str(expected_number) or not chapter.name.startswith(f"{expected_number:02d}-"):
            errors.append(
                f"{readme.relative_to(root)}: expected chapter {expected_number} "
                f"to use a {expected_number:02d}- filename, found {number}: {target}"
            )
        listed.append(chapter)

    actual = sorted(
        path.name
        for path in (root / ATLAS_RELATIVE).glob("*.md")
        if CHAPTER_FILE_PATTERN.match(path.name)
    )
    listed_names = [path.name for path in listed]
    if sorted(listed_names) != actual:
        errors.append(
            f"{readme.relative_to(root)}: chapter links do not match atlas files "
            f"(listed {len(listed_names)}, found {len(actual)})"
        )

    return listed, errors


def _check_local_links(root: Path, markdown_files: list[Path]) -> tuple[int, list[str]]:
    errors: list[str] = []
    checked = 0
    for relative_path in markdown_files:
        source = root / relative_path
        if not source.is_file():
            errors.append(f"{relative_path}: missing atlas chapter")
            continue
        content = source.read_text(encoding="utf-8")
        for match in MARKDOWN_LINK_PATTERN.finditer(content):
            target = _link_target(match.group(1))
            destination = _local_link_path(source, target)
            if destination is None:
                continue
            checked += 1
            try:
                destination.relative_to(root)
            except ValueError:
                errors.append(
                    f"{relative_path}: local link target escapes repository {target}"
                )
                continue
            if not destination.exists():
                errors.append(
                    f"{relative_path}: missing local link target {target}"
                )
    return checked, errors


def _check_test_inventory(root: Path, atlas_text: str) -> list[str]:
    errors: list[str] = []
    declaration_pattern = re.compile(
        r"^func\s+(Test[^\s(]+|Benchmark[^\s(]+|Fuzz[^\s(]+)\s*\(",
        re.MULTILINE,
    )
    for test_file in sorted(root.rglob("*_test.go")):
        if ".git" in test_file.parts:
            continue
        source = test_file.read_text(encoding="utf-8")
        relative = test_file.relative_to(root)
        for declaration in declaration_pattern.findall(source):
            if not re.search(
                r"(?<![A-Za-z0-9_])" + re.escape(declaration) + r"(?![A-Za-z0-9_])",
                atlas_text,
            ):
                errors.append(
                    f"{relative}: test inventory missing declaration {declaration}"
                )
    return errors


def _source_pin(root: Path, readme: Path) -> tuple[Optional[str], Optional[str]]:
    content = readme.read_text(encoding="utf-8")
    match = PIN_PATTERN.search(content)
    if not match:
        return None, "architecture atlas README is missing a 40-character source snapshot"
    pin = match.group(1)
    try:
        result = subprocess.run(
            ["git", "-C", str(root), "rev-parse", "--verify", "HEAD"],
            check=True,
            capture_output=True,
            text=True,
        )
    except (OSError, subprocess.CalledProcessError) as error:
        return None, f"cannot read repository HEAD: {error}"
    return pin, result.stdout.strip()


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--root",
        type=Path,
        default=Path(__file__).resolve().parent.parent,
        help="repository root (defaults to the parent of scripts/)",
    )
    args = parser.parse_args()
    root = args.root.resolve()
    readme = root / ATLAS_RELATIVE / "README.md"
    if not readme.is_file():
        print(f"atlas coverage: missing {ATLAS_RELATIVE / 'README.md'}", file=sys.stderr)
        return 1

    chapters, errors = _check_chapter_index(root, readme)
    markdown_files = [ATLAS_RELATIVE / "README.md"]
    markdown_files.extend(ATLAS_RELATIVE / chapter for chapter in chapters)
    link_count, link_errors = _check_local_links(root, markdown_files)
    errors.extend(link_errors)

    atlas_text = "\n".join(
        (root / relative).read_text(encoding="utf-8")
        for relative in [ATLAS_RELATIVE / "README.md"]
        + [ATLAS_RELATIVE / chapter for chapter in chapters]
        if (root / relative).is_file()
    )
    errors.extend(_check_test_inventory(root, atlas_text))

    pin, head_or_error = _source_pin(root, readme)
    if pin is None:
        errors.append(head_or_error or "invalid source pin")
    elif head_or_error is None:
        errors.append("cannot determine repository HEAD")
    elif pin != head_or_error:
        print(
            "WARNING: architecture atlas source pin is stale "
            f"(pinned {pin}; HEAD {head_or_error})",
            file=sys.stderr,
        )

    if errors:
        for error in errors:
            print(f"atlas coverage: {error}", file=sys.stderr)
        return 1

    print(
        f"atlas coverage: PASS ({len(chapters)} chapters, "
        f"{link_count} local links)"
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
