#!/usr/bin/env python3
"""Reject Node/source/test artifacts in a connector delivery package.

Usage:
  check-connector-package.py --dir <package-dir> [--max-bytes N] [--require-binaries]
  check-connector-package.py --archive <tar.gz|zip> [--max-bytes N] [--require-binaries]

The check is deliberately about delivery contents, not about build logs or docs in the
repository. A connector package may contain Go binaries, thin bootstrap scripts, a concise
README/config example and SHA256SUMS; it must not contain Node, readable JS/TS source,
tests, build scripts or implementation docs.
"""

from __future__ import annotations

import argparse
import os
import sys
import tarfile
import zipfile
from pathlib import Path

FORBIDDEN_NAMES = {
    "node", "node.exe", "package.json", "package-lock.json", "tsconfig.json",
    "server.js", "cli.js", "instance.js", "setup.js", "setup-tls.js",
}
FORBIDDEN_SUFFIXES = (".js", ".mjs", ".cjs", ".ts", ".tsx")
FORBIDDEN_SEGMENTS = {
    "node_modules", "runtime", "src", "dist-package", "__tests__", "test", "tests",
}
# Implementation/protocol documentation is not part of the user-facing delivery.
FORBIDDEN_RELATIVE = {
    "docs/connector.md", "docs/connector-container.md", "docs/windows-connector-acceptance.md",
    "docs/design", "docs/adr",
}
REQUIRED_BINARIES = {
    "feedstock-connector": "feedstock-connector",
    "feedstock-connector-download": "feedstock-connector-download",
    "feedstock-connector-ingest": "feedstock-connector-ingest",
}


def rel_posix(path: str) -> str:
    return path.replace("\\", "/").lstrip("./")


def check_relative(rel: str, violations: list[str]) -> None:
    parts = rel.split("/")
    for segment in parts:
        if segment in FORBIDDEN_SEGMENTS:
            violations.append(f"forbidden directory segment: {segment} ({rel})")
            break
    name = parts[-1]
    if name in FORBIDDEN_NAMES:
        violations.append(f"forbidden file: {rel}")
    if name.endswith(FORBIDDEN_SUFFIXES):
        violations.append(f"forbidden source/JS file: {rel}")
    padded = "/" + rel + "/"
    for forbidden in FORBIDDEN_RELATIVE:
        if rel == forbidden or rel.startswith(forbidden + "/") or ("/" + forbidden + "/") in padded:
            violations.append(f"implementation documentation in package: {rel}")
            break


def check_dir(root: Path) -> tuple[list[str], list[str], list[tuple[str, int]]]:
    violations: list[str] = []
    files: list[tuple[str, int]] = []
    for current, dirs, names in os.walk(root):
        dirs[:] = [d for d in dirs if d not in {".git"}]
        for name in names:
            path = Path(current) / name
            rel = rel_posix(str(path.relative_to(root)))
            check_relative(rel, violations)
            try:
                files.append((rel, path.stat().st_size))
            except OSError as exc:
                violations.append(f"cannot stat {rel}: {exc}")
    return violations, [rel for rel, _ in files], files


def safe_archive_member(name: str) -> str:
    rel = rel_posix(name)
    if rel.startswith("/") or ".." in Path(rel).parts:
        raise ValueError(f"unsafe archive path: {name}")
    return rel


def check_archive(path: Path) -> tuple[list[str], list[str], list[tuple[str, int]]]:
    violations: list[str] = []
    files: list[tuple[str, int]] = []
    if path.name.endswith(".zip"):
        with zipfile.ZipFile(path) as archive:
            for info in archive.infolist():
                if info.is_dir():
                    continue
                rel = safe_archive_member(info.filename)
                check_relative(rel, violations)
                files.append((rel, info.file_size))
    else:
        with tarfile.open(path, "r:*") as archive:
            for member in archive.getmembers():
                if not member.isfile():
                    continue
                rel = safe_archive_member(member.name)
                check_relative(rel, violations)
                files.append((rel, member.size))
    return violations, [rel for rel, _ in files], files


def main(argv: list[str]) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    source = parser.add_mutually_exclusive_group(required=True)
    source.add_argument("--dir", type=Path)
    source.add_argument("--archive", type=Path)
    parser.add_argument("--max-bytes", type=int, default=40 * 1024 * 1024)
    parser.add_argument("--require-binaries", action="store_true")
    args = parser.parse_args(argv)

    if args.dir:
        if not args.dir.is_dir():
            parser.error(f"not a directory: {args.dir}")
        violations, names, files = check_dir(args.dir)
    else:
        if not args.archive.is_file():
            parser.error(f"not a file: {args.archive}")
        try:
            violations, names, files = check_archive(args.archive)
        except (OSError, tarfile.TarError, zipfile.BadZipFile, ValueError) as exc:
            print(f"connector package check failed: {exc}", file=sys.stderr)
            return 1

    total = sum(size for _, size in files)
    if total > args.max_bytes:
        violations.append(f"package too large: {total} bytes > {args.max_bytes}")
    if args.require_binaries:
        basenames = {Path(name).name for name in names}
        for stem in REQUIRED_BINARIES:
            if stem not in basenames and f"{stem}.exe" not in basenames:
                violations.append(f"missing connector binary: {stem}")

    if violations:
        print("connector package check failed:", file=sys.stderr)
        for violation in violations:
            print(f"  - {violation}", file=sys.stderr)
        return 1
    print(f"connector package check passed: {len(files)} files, {total} bytes")
    return 0


if __name__ == "__main__":
    raise SystemExit(main(sys.argv[1:]))
