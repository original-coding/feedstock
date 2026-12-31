#!/usr/bin/env python3
"""Validate a connector delivery package (Linux standalone, Linux container or Windows zip).

Usage:
  check-connector-package.py --dir <package-dir> [--platform linux|container|windows]
                             [--require-binaries] [--require-sha256sums] [--max-bytes N]
  check-connector-package.py --archive <tar.gz|zip> [--platform linux|container|windows]
                             [--require-binaries] [--require-sha256sums] [--max-bytes N]

The check is about delivery contents, not about repository build logs or docs:
two Go binaries, thin bootstrap/entry scripts, minimal README/config example,
RELEASE-INFO and SHA256SUMS. It rejects Node/JS/TS runtime or source artifacts,
tests/build scripts, implementation docs, legacy helper scripts, secrets and
build-machine paths, and validates archive layout, script encodings, PE/ELF
headers and package size.
"""

from __future__ import annotations

import argparse
import hashlib
import os
import re
import stat
import struct
import subprocess
import sys
import tarfile
import tempfile
import zipfile
from pathlib import Path

NAME = "feedstock-connector"
BINARIES = ("feedstock-connector", "feedstock-connector-agent")
WINDOWS_BINARIES = tuple(name + ".exe" for name in BINARIES)

FORBIDDEN_SEGMENTS = {
    "node_modules", "runtime", "src", "tests", "test", "dist", "dist-package",
    "__tests__", "skills", "tmp", ".git", ".scratch", "docs", "spec", "web",
}
FORBIDDEN_NAMES = {
    "node", "node.exe", "package.json", "package-lock.json", "tsconfig.json",
    "BUILD-INFO.json", "connector-control.sh", "connector-cli.sh",
    "connector-cli-install.sh", "connector-ca-trust.sh",
    "install-connector-standalone.sh", "server.js", "cli.js", "instance.js",
}
FORBIDDEN_SUFFIXES = (".js", ".mjs", ".cjs", ".ts", ".tsx", ".log", ".test")
ALLOWED_ROOT_SCRIPTS = {"install-connector.sh", "connector.sh"}
ALLOWED_WINDOWS_ROOT = {
    "install-connector-windows.cmd", "install-connector-windows.ps1",
    "uninstall-connector-windows.cmd", "uninstall-connector-windows.ps1",
    "feedstock-connector.cmd", "feedstock-connector.ps1",
    "connector.cmd", "connector.ps1",
    "feedstock-connector-cli.cmd", "feedstock-connector-cli.ps1",
    "feedstock-connector-tray.cmd", "feedstock-connector-tray.ps1",
    "feedstock-connector.ico",
}
LINUX_REQUIRED = {
    "install-connector.sh", "connector.sh",
    "feedstock-connector", "feedstock-connector-agent",
    "config.example.json", "README.md", "RELEASE-INFO", "SHA256SUMS",
}
CONTAINER_EXTRA = {
    "docker/connector-compose.yaml", "images/manifest.env", "images/connector.tar",
}
WINDOWS_REQUIRED = set(ALLOWED_WINDOWS_ROOT) | {
    "bin/feedstock-connector.exe", "bin/feedstock-connector-agent.exe",
    "config.example.json", "README.md", "RELEASE-INFO", "SHA256SUMS",
}
WINDOWS_BIN_REQUIRED = {
    "bin/feedstock-connector.exe", "bin/feedstock-connector-agent.exe",
}

# Exact delivery file counts (Linux standalone 8, container 11, Windows 19).
EXPECTED_FILE_COUNTS = {"linux": 8, "container": 11, "windows": 19}

# Default size ceilings (bytes) per platform; overridable with --max-bytes.
DEFAULT_MAX_BYTES = {
    "linux": 72 * 1024 * 1024,
    "windows": 72 * 1024 * 1024,
    "container": 180 * 1024 * 1024,
}

TEXT_FORBIDDEN_PATTERNS = [
    (re.compile(r"node_modules"), "Node modules reference"),
    (re.compile(r"package\.json|package-lock\.json|tsconfig\.json"), "Node package metadata reference"),
    (re.compile(r"package\.mjs|verify-package|BUILD-INFO\.json"), "legacy Node build metadata reference"),
    (re.compile(r"connector-control\.sh|connector-cli\.sh|connector-cli-install\.sh|connector-ca-trust\.sh|install-connector-standalone\.sh"), "legacy helper script reference"),
    (re.compile(r"node\s+-e\b"), "Node inline evaluation (e.g. node -e)"),
    (re.compile(r"runtime[/\\]bin[/\\]node|runtime[/\\]node\.exe"), "bundled Node runtime reference"),
    (re.compile(r"dist[/\\]server\.js|dist[/\\]cli\.js|dist[/\\]instance\.js|bin[/\\]feedstock-connector\.cjs"), "Node dist artifact reference"),
    (re.compile(r"NODE_IMAGE|NPM_REGISTRY|NODE_DIST_MIRROR|FEEDSTOCK_NODE_"), "Node build variable reference"),
]
SECRET_PATTERNS = [
    (re.compile(r"-----BEGIN (?:[A-Z0-9 ]+ )?PRIVATE KEY-----"), "private key content"),
    (re.compile(r"-----BEGIN CERTIFICATE-----"), "certificate content"),
    (re.compile(r"fspat_[A-Za-z0-9_-]{8,}"), "PAT token"),
    (re.compile(r"fsc_[A-Za-z0-9_-]{16,}"), "connector credential"),
]
ALLOWED_PLACEHOLDERS = ("fsc_replace_with_connector_credential",)
BUILD_PATH_PATTERNS = [
    (re.compile(rb"/home/[A-Za-z0-9_./-]+"), "build-machine /home path"),
    (re.compile(rb"[A-Za-z]:\\Users\\"), "build-machine Windows user path"),
]


class Entry:
    __slots__ = ("rel", "path", "size", "mode")

    def __init__(self, rel: str, path: Path, size: int, mode: int):
        self.rel = rel
        self.path = path
        self.size = size
        self.mode = mode


def sha256_file(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as handle:
        for chunk in iter(lambda: handle.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def normalize_rel(name: str) -> str:
    rel = name.replace("\\", "/")
    while rel.startswith("./"):
        rel = rel[2:]
    return rel.lstrip("/")


def safe_rel(rel: str) -> bool:
    if not rel or rel.startswith("/") or "\\" in rel or ":" in rel:
        return False
    parts = rel.split("/")
    if any(part in ("", ".", "..") for part in parts):
        return False
    return True


def strip_top_dir(members: list[str]) -> tuple[str | None, list[str]]:
    """Return (top_dir_to_strip, normalized_member_names) for an archive."""
    names = [normalize_rel(name) for name in members if normalize_rel(name)]
    tops = {name.split("/", 1)[0] for name in names}
    has_root_file = any("/" not in name for name in names)
    if len(tops) == 1 and not has_root_file:
        top = next(iter(tops))
        prefix = top + "/"
        return top, [name[len(prefix):] for name in names if name.startswith(prefix)]
    return None, names


def extract_archive(archive: Path, dest: Path, violations: list[str]) -> tuple[str | None, bool]:
    """Extract a .tar.gz/.tar/.zip archive into dest, validating member paths first.

    Returns (top_dir, is_windows_zip).
    """
    is_zip = archive.name.lower().endswith(".zip")
    if is_zip:
        with zipfile.ZipFile(archive) as zf:
            infos = zf.infolist()
            file_infos = [info for info in infos if not info.is_dir()]
            for info in infos:
                norm = normalize_rel(info.filename)
                if not safe_rel(norm):
                    raise ValueError(f"unsafe archive path: {info.filename}")
                mode = (info.external_attr >> 16) & 0o170000
                if mode == stat.S_IFLNK:
                    violations.append(f"symlink in archive: {info.filename}")
            top, names = strip_top_dir([info.filename for info in file_infos])
            for info in file_infos:
                norm = normalize_rel(info.filename)
                rel = norm[len(top) + 1:] if top else norm
                if not rel:
                    continue
                target = dest / rel
                target.parent.mkdir(parents=True, exist_ok=True)
                target.write_bytes(zf.read(info))
                mode = (info.external_attr >> 16) & 0o777
                if mode:
                    os.chmod(target, mode)
        return top, True
    with tarfile.open(archive, "r:*") as tf:
        members = tf.getmembers()
        names = []
        for member in members:
            norm = normalize_rel(member.name)
            if not safe_rel(norm):
                raise ValueError(f"unsafe archive path: {member.name}")
            if member.issym() or member.islnk():
                violations.append(f"symlink/hardlink in archive: {member.name}")
                continue
            if member.isdir():
                names.append(norm + "/")
                continue
            if not member.isfile():
                violations.append(f"special file in archive: {member.name}")
                continue
            names.append(norm)
        file_names = [name for name in names if not name.endswith("/")]
        top, _ = strip_top_dir(file_names)
        for member in members:
            if not member.isfile():
                continue
            norm = normalize_rel(member.name)
            rel = norm[len(top) + 1:] if top and norm.startswith(top + "/") else norm
            if not rel:
                continue
            target = dest / rel
            target.parent.mkdir(parents=True, exist_ok=True)
            source = tf.extractfile(member)
            if source is None:
                continue
            data = source.read()
            source.close()
            target.write_bytes(data)
            os.chmod(target, member.mode & 0o777)
    return top, False


def collect_entries(root: Path, violations: list[str]) -> dict[str, Entry]:
    entries: dict[str, Entry] = {}
    for current, dirs, names in os.walk(root, followlinks=False):
        dirs.sort()
        names.sort()
        current_path = Path(current)
        rel_dir = current_path.relative_to(root).as_posix()
        if rel_dir == ".":
            rel_dir = ""
        if rel_dir:
            for name in list(dirs):
                full = current_path / name
                if full.is_symlink():
                    violations.append(f"symlink directory in package: {(rel_dir + '/' + name)}")
                    dirs.remove(name)
        for name in names:
            full = current_path / name
            rel = f"{rel_dir}/{name}" if rel_dir else name
            try:
                info = full.lstat()
            except OSError as exc:
                violations.append(f"cannot stat {rel}: {exc}")
                continue
            if stat.S_ISLNK(info.st_mode):
                violations.append(f"symlink in package: {rel}")
                continue
            if not stat.S_ISREG(info.st_mode):
                violations.append(f"non-regular file in package: {rel}")
                continue
            entries[rel] = Entry(rel, full, info.st_size, info.st_mode & 0o777)
    return entries


def detect_platform(entries: dict[str, Entry]) -> str:
    names = set(entries)
    if "images/connector.tar" in names or "images/manifest.env" in names:
        return "container"
    if "bin/feedstock-connector.exe" in names or any(name.endswith(".cmd") for name in names):
        return "windows"
    return "linux"


def check_relative(rel: str, platform: str, violations: list[str]) -> None:
    parts = rel.split("/")
    for segment in parts:
        if segment in FORBIDDEN_SEGMENTS:
            violations.append(f"forbidden directory segment: {segment} ({rel})")
            break
    name = parts[-1]
    if name in FORBIDDEN_NAMES:
        violations.append(f"forbidden file: {rel}")
    if name.endswith(FORBIDDEN_SUFFIXES) or ".test." in name:
        violations.append(f"forbidden source/test/log file: {rel}")
    if name.startswith(".") and name not in (".gitkeep",):
        violations.append(f"hidden file in package: {rel}")
    if rel in ("README.md", "RELEASE-INFO", "SHA256SUMS", "config.example.json") and "/" in rel:
        violations.append(f"{rel} must be at the package root")
    if rel.endswith(".sh"):
        if platform == "windows":
            violations.append(f"shell script in Windows package: {rel}")
        elif rel not in ALLOWED_ROOT_SCRIPTS:
            violations.append(f"unexpected shell script in package: {rel}")
    if platform == "windows":
        if rel in ALLOWED_WINDOWS_ROOT:
            pass
        elif rel in WINDOWS_BIN_REQUIRED:
            pass
        elif rel.startswith("bin/"):
            if name.endswith(".exe") and rel not in WINDOWS_BIN_REQUIRED:
                violations.append(f"unexpected executable in bin/: {rel}")
        elif name.endswith((".cmd", ".ps1")):
            violations.append(f"Windows script outside allowed root names: {rel}")
        else:
            if name.endswith((".exe", ".dll", ".ico", ".sh", ".tar", ".gz", ".zip")):
                violations.append(f"unexpected file in Windows package: {rel}")
    elif platform == "linux":
        if name.endswith((".exe", ".cmd", ".ps1", ".ico", ".dll")):
            violations.append(f"Windows artifact in Linux package: {rel}")
    elif platform == "container":
        if name.endswith((".exe", ".cmd", ".ps1", ".ico", ".dll")):
            violations.append(f"Windows artifact in container package: {rel}")
        if rel.startswith("docker/") and rel != "docker/connector-compose.yaml":
            violations.append(f"unexpected docker/ file: {rel}")
        if rel.startswith("images/") and rel not in ("images/manifest.env", "images/connector.tar"):
            violations.append(f"unexpected images/ file: {rel}")


def parse_key_value(text: str) -> dict[str, str]:
    result: dict[str, str] = {}
    for line in text.splitlines():
        line = line.strip().lstrip("\ufeff")
        if not line or line.startswith("#"):
            continue
        if "=" not in line:
            continue
        key, value = line.split("=", 1)
        result[key.strip()] = value.strip()
    return result


def validate_release_info(root: Path, platform: str, violations: list[str]) -> dict[str, str]:
    path = root / "RELEASE-INFO"
    if not path.is_file():
        return {}
    try:
        info = parse_key_value(path.read_text(encoding="utf-8"))
    except (OSError, UnicodeDecodeError) as exc:
        violations.append(f"RELEASE-INFO unreadable: {exc}")
        return {}
    required = ("name", "format", "version", "release_version", "project_version", "commit", "created_at", "pattern", "platform")
    for key in required:
        if not info.get(key):
            violations.append(f"RELEASE-INFO missing field: {key}")
    if info.get("name") != NAME:
        violations.append(f"RELEASE-INFO name must be {NAME}: {info.get('name')}")
    if info.get("format") != "1":
        violations.append(f"RELEASE-INFO format must be 1: {info.get('format')}")
    version = info.get("version", "")
    commit = info.get("commit", "")
    release = info.get("release_version", "")
    if not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9_.-]*", version or ""):
        violations.append(f"RELEASE-INFO invalid version: {version}")
    if not re.fullmatch(r"[0-9a-f]{40}", commit or ""):
        violations.append(f"RELEASE-INFO commit must be 40 lowercase hex chars: {commit}")
    if version and commit and release != f"{version}-{commit[:9]}":
        violations.append(f"RELEASE-INFO release_version must be {version}-{commit[:9]}: {release}")
    expected = {
        "linux": ("standalone", "linux-x86_64"),
        "windows": ("windows", "windows-x64"),
        "container": ("container", None),
    }[platform]
    if info.get("pattern") != expected[0]:
        violations.append(f"RELEASE-INFO pattern must be {expected[0]}: {info.get('pattern')}")
    if expected[1] is not None and info.get("platform") != expected[1]:
        violations.append(f"RELEASE-INFO platform must be {expected[1]}: {info.get('platform')}")
    if platform == "container":
        if info.get("platform") not in ("linux-amd64", "linux-arm64"):
            violations.append(f"RELEASE-INFO platform must be linux-amd64 or linux-arm64: {info.get('platform')}")
        image = info.get("image", "")
        if image != f"{NAME}:{release}":
            violations.append(f"RELEASE-INFO image must be {NAME}:{release}: {image}")
    return info


def validate_sha256sums(root: Path, entries: dict[str, Entry], violations: list[str]) -> bool:
    path = root / "SHA256SUMS"
    if not path.is_file():
        violations.append("missing SHA256SUMS")
        return False
    try:
        text = path.read_text(encoding="utf-8")
    except (OSError, UnicodeDecodeError) as exc:
        violations.append(f"SHA256SUMS unreadable: {exc}")
        return False
    listed: dict[str, str] = {}
    for line in text.splitlines():
        if not line.strip():
            continue
        match = re.fullmatch(r"([0-9a-fA-F]{64}) [ *](.+)", line.rstrip("\r"))
        if not match:
            violations.append(f"SHA256SUMS malformed line: {line[:80]}")
            continue
        digest = match.group(1).lower()
        rel = normalize_rel(match.group(2))
        if not safe_rel(rel):
            violations.append(f"SHA256SUMS unsafe path: {match.group(2)}")
            continue
        if rel in listed:
            violations.append(f"SHA256SUMS duplicate path: {rel}")
            continue
        listed[rel] = digest
    actual = set(entries) - {"SHA256SUMS"}
    for rel in sorted(actual - set(listed)):
        violations.append(f"SHA256SUMS missing entry for package file: {rel}")
    for rel in sorted(set(listed) - actual):
        violations.append(f"SHA256SUMS lists file not present in package: {rel}")
    for rel, digest in sorted(listed.items()):
        entry = entries.get(rel)
        if entry is None:
            continue
        actual_digest = sha256_file(entry.path)
        if actual_digest != digest:
            violations.append(f"SHA256SUMS mismatch for {rel}")
    if not listed:
        violations.append("SHA256SUMS is empty")
    return True


def check_elf(path: Path, rel: str, violations: list[str]) -> bool:
    data = path.read_bytes()
    if len(data) < 64 or data[:4] != b"\x7fELF":
        violations.append(f"not an ELF binary: {rel}")
        return False
    ei_class = data[4]
    ei_data = data[5]
    if ei_class != 2 or ei_data != 1:
        violations.append(f"unexpected ELF class/endianness (want 64-bit little-endian): {rel}")
        return True
    e_type = struct.unpack_from("<H", data, 16)[0]
    if e_type not in (2, 3):
        violations.append(f"ELF type is not executable/PIE: {rel} ({e_type})")
    e_phoff = struct.unpack_from("<Q", data, 32)[0]
    e_phentsize = struct.unpack_from("<H", data, 54)[0]
    e_phnum = struct.unpack_from("<H", data, 56)[0]
    if e_phoff == 0 or e_phnum == 0 or e_phentsize < 56:
        violations.append(f"ELF has no usable program headers: {rel}")
        return True
    for index in range(e_phnum):
        offset = e_phoff + index * e_phentsize
        if offset + 4 > len(data):
            violations.append(f"ELF program header out of range: {rel}")
            break
        p_type = struct.unpack_from("<I", data, offset)[0]
        if p_type == 3:  # PT_INTERP
            violations.append(f"ELF binary is dynamically linked (PT_INTERP): {rel}")
            break
    if len(data) < 1024 * 1024:
        violations.append(f"ELF binary suspiciously small: {rel} ({len(data)} bytes)")
    return True


def check_pe(path: Path, rel: str, violations: list[str]) -> bool:
    data = path.read_bytes()
    if len(data) < 0x40 or data[:2] != b"MZ":
        violations.append(f"not a PE executable (missing MZ): {rel}")
        return False
    pe_offset = struct.unpack_from("<I", data, 0x3C)[0]
    if pe_offset + 24 > len(data) or data[pe_offset:pe_offset + 4] != b"PE\x00\x00":
        violations.append(f"not a PE executable (missing PE signature): {rel}")
        return False
    machine = struct.unpack_from("<H", data, pe_offset + 4)[0]
    if machine != 0x8664:
        violations.append(f"PE machine is not x64 (0x8664): {rel} (0x{machine:x})")
    if len(data) < 1024 * 1024:
        violations.append(f"PE binary suspiciously small: {rel} ({len(data)} bytes)")
    return True


def run_binary(path: Path, args: list[str], timeout: int = 15) -> tuple[int, str, str]:
    try:
        proc = subprocess.run(
            [str(path), *args], capture_output=True, text=True, timeout=timeout,
            stdin=subprocess.DEVNULL, env={"PATH": os.environ.get("PATH", "/usr/bin:/bin")},
        )
        return proc.returncode, proc.stdout.strip(), proc.stderr.strip()
    except (OSError, subprocess.SubprocessError) as exc:
        return -1, "", str(exc)


def validate_binaries(root: Path, entries: dict[str, Entry], platform: str, release: dict[str, str], violations: list[str]) -> None:
    if platform == "windows":
        for name in WINDOWS_BINARIES:
            rel = f"bin/{name}"
            entry = entries.get(rel)
            if entry is None:
                violations.append(f"missing connector binary: {rel}")
                continue
            if not name.endswith(".exe"):
                violations.append(f"Windows connector binary must end with .exe: {rel}")
            check_pe(entry.path, rel, violations)
        return

    host_arch = {"x86_64": "amd64", "amd64": "amd64", "aarch64": "arm64", "arm64": "arm64"}.get(os.uname().machine, os.uname().machine)
    expected_arch = "amd64"
    if platform == "container":
        expected_arch = str(release.get("platform", "linux-amd64")).split("-")[-1]
    can_run = platform != "windows" and host_arch == expected_arch and sys.platform.startswith("linux")
    expected_version = release.get("release_version", "")
    for name in BINARIES:
        entry = entries.get(name)
        if entry is None:
            violations.append(f"missing connector binary: {name}")
            continue
        if entry.mode & 0o111 == 0:
            violations.append(f"connector binary is not executable: {name}")
        check_elf(entry.path, name, violations)
        if not can_run:
            continue
        code, out, err = run_binary(entry.path, ["--version"])
        expected = f"{name} {expected_version}"
        if code != 0 or out.splitlines()[:1] != [expected]:
            violations.append(f"{name} --version mismatch (want {expected!r}, got {out!r}, rc={code}, err={err[:120]!r})")
        code, out, err = run_binary(entry.path, ["--help"])
        if code != 0:
            violations.append(f"{name} --help failed (rc={code}, err={err[:120]!r})")


def validate_container_manifest(root: Path, entries: dict[str, Entry], release: dict[str, str], violations: list[str]) -> None:
    manifest_path = root / "images/manifest.env"
    if not manifest_path.is_file():
        return
    manifest = parse_key_value(manifest_path.read_text(encoding="utf-8"))
    for key in ("IMAGE_FORMAT", "IMAGE_ARCH", "IMAGE_CONNECTOR_NAME", "IMAGE_CONNECTOR_FILE"):
        if not manifest.get(key):
            violations.append(f"images/manifest.env missing key: {key}")
    if manifest.get("IMAGE_FORMAT") != "1":
        violations.append(f"images/manifest.env IMAGE_FORMAT must be 1: {manifest.get('IMAGE_FORMAT')}")
    arch = manifest.get("IMAGE_ARCH", "")
    if arch not in ("linux/amd64", "linux/arm64"):
        violations.append(f"images/manifest.env IMAGE_ARCH invalid: {arch}")
    platform = release.get("platform", "")
    if arch and platform and platform != arch.replace("/", "-"):
        violations.append(f"IMAGE_ARCH {arch} does not match RELEASE-INFO platform {platform}")
    name = manifest.get("IMAGE_CONNECTOR_NAME", "")
    if name and release.get("image") and name != release.get("image"):
        violations.append(f"IMAGE_CONNECTOR_NAME {name} does not match RELEASE-INFO image {release.get('image')}")
    image_file = manifest.get("IMAGE_CONNECTOR_FILE", "")
    if image_file != "images/connector.tar":
        violations.append(f"IMAGE_CONNECTOR_FILE must be images/connector.tar: {image_file}")
    tar = entries.get("images/connector.tar")
    if tar is None or tar.size < 1024 * 1024:
        violations.append("images/connector.tar missing or too small")
    elif tar.size < 1024 * 1024:
        violations.append("images/connector.tar too small")


def is_text_entry(entry: Entry) -> bool:
    if entry.rel.endswith((".exe", ".ico", ".tar", ".png", ".jpg", ".zip", ".gz")):
        return False
    try:
        with entry.path.open("rb") as handle:
            head = handle.read(8192)
    except OSError:
        return False
    if b"\x00" in head:
        return False
    if entry.rel in BINARIES:
        return False
    return True


def validate_text(entries: dict[str, Entry], violations: list[str]) -> None:
    for rel, entry in sorted(entries.items()):
        try:
            raw = entry.path.read_bytes()
        except OSError as exc:
            violations.append(f"cannot read {rel}: {exc}")
            continue
        for pattern, label in BUILD_PATH_PATTERNS:
            if pattern.search(raw):
                violations.append(f"build-machine path in package ({label}): {rel}")
                break
        if not is_text_entry(entry):
            continue
        try:
            text = raw.decode("utf-8")
        except UnicodeDecodeError:
            violations.append(f"text file is not valid UTF-8: {rel}")
            continue
        sanitized = text
        for placeholder in ALLOWED_PLACEHOLDERS:
            sanitized = sanitized.replace(placeholder, "")
        for pattern, label in SECRET_PATTERNS:
            if pattern.search(sanitized):
                violations.append(f"sensitive content in package ({label}): {rel}")
        for pattern, label in TEXT_FORBIDDEN_PATTERNS:
            # The installer legitimately references legacy helper names when cleaning up
            # baselines from earlier installations; the files themselves must not be present.
            if rel == "install-connector.sh" and label == "legacy helper script reference":
                continue
            if pattern.search(text):
                violations.append(f"forbidden content in package ({label}): {rel}")


def validate_windows_scripts(entries: dict[str, Entry], violations: list[str]) -> None:
    for rel, entry in sorted(entries.items()):
        if rel.endswith(".cmd"):
            raw = entry.path.read_bytes()
            try:
                raw.decode("ascii")
            except UnicodeDecodeError:
                violations.append(f"Windows .cmd must be ASCII: {rel}")
            if b"\r\n" not in raw:
                violations.append(f"Windows .cmd must use CRLF: {rel}")
            if b"\n" in raw.replace(b"\r\n", b""):
                violations.append(f"Windows .cmd has bare LF: {rel}")
            for byte in raw.replace(b"\r\n", b""):
                if byte < 0x20 and byte != 0x09:
                    violations.append(f"Windows .cmd contains C0 control character: {rel}")
                    break
        elif rel.endswith(".ps1"):
            raw = entry.path.read_bytes()
            has_bom = raw.startswith(b"\xef\xbb\xbf")
            try:
                text = raw.decode("utf-8-sig")
            except UnicodeDecodeError:
                violations.append(f"Windows .ps1 is not valid UTF-8: {rel}")
                continue
            non_ascii = any(ord(ch) > 127 for ch in text)
            if non_ascii and not has_bom:
                violations.append(f"Chinese .ps1 must be UTF-8 with BOM: {rel}")
            if b"\r\n" not in raw:
                violations.append(f"Windows .ps1 must use CRLF: {rel}")
            if b"\n" in raw.replace(b"\r\n", b""):
                violations.append(f"Windows .ps1 has bare LF: {rel}")
            for ch in text:
                if ord(ch) < 0x20 and ch not in ("\r", "\n", "\t"):
                    violations.append(f"Windows .ps1 contains C0 control character: {rel}")
                    break
    ico = entries.get("feedstock-connector.ico")
    if ico is not None:
        head = ico.path.read_bytes()[:4]
        if head != b"\x00\x00\x01\x00":
            violations.append("feedstock-connector.ico is not a valid ICO file")

    def text_of(name: str) -> str:
        entry = entries.get(name)
        if entry is None:
            return ""
        try:
            return entry.path.read_text(encoding="utf-8-sig")
        except (OSError, UnicodeDecodeError):
            return ""

    def require(name: str, needles: list[str]) -> None:
        text = text_of(name)
        for needle in needles:
            if needle not in text:
                violations.append(f"{name} missing expected content: {needle}")

    require("feedstock-connector-cli.cmd", ["feedstock-connector-managed: v1", "feedstock-connector-cli.ps1", "%*", "ERRORLEVEL"])
    require("feedstock-connector-cli.ps1", ["feedstock-connector-managed: v1", "feedstock-connector-cli.exe", "$LASTEXITCODE"])
    require("connector.cmd", ["connector.ps1", "%*", "ERRORLEVEL"])
    require("connector.ps1", ["FEEDSTOCK_CONNECTOR_CONTROL_ENTRY", "FEEDSTOCK_CONNECTOR_INSTALL_DIR", "app\\bin\\feedstock-connector.exe", "uninstall-connector-windows.ps1"])
    require("feedstock-connector.cmd", ["feedstock-connector.ps1", "%*", "ERRORLEVEL"])
    require("feedstock-connector.ps1", ["bin\\feedstock-connector.exe", "$LASTEXITCODE"])
    require("feedstock-connector-tray.cmd", ["feedstock-connector-tray.ps1", "powershell.exe"])
    require("feedstock-connector-tray.ps1", ["feedstock-connector.exe", "serve", "connector.pid", "mcp config --client", "-InstallDir"])
    require("install-connector-windows.cmd", ["install-connector-windows.ps1", "%*", "ERRORLEVEL"])
    require("uninstall-connector-windows.cmd", ["uninstall-connector-windows.ps1", "%*", "ERRORLEVEL"])
    require("install-connector-windows.ps1", [
        "FEEDSTOCK_CONNECTOR_BOOTSTRAP", "--no-install-system-ca", "ca", "trust",
        "SHA256SUMS", "GLOBAL_CLI_BINARY", "feedstock-connector-cli.exe", "feedstock-connector-agent.exe",
        "New-Shortcut", "PurgeData", "-Status",
        # Legacy cleanup must remain so upgrades remove old agent tools.
        "feedstock-connector-download.exe", "feedstock-connector-ingest.exe",
    ])
    require("uninstall-connector-windows.ps1", [
        "-PurgeData", "-Yes", "uninstall", "feedstock-connector-cli.exe", "feedstock-connector-agent.exe",
        "feedstock-connector-download.exe", "feedstock-connector-ingest.exe",
    ])
    # Thin wrappers must not reference Node runtime/process handling.
    for name in (
        "connector.ps1", "connector.cmd", "feedstock-connector.ps1", "feedstock-connector.cmd",
        "feedstock-connector-cli.ps1", "feedstock-connector-cli.cmd", "feedstock-connector-tray.cmd",
    ):
        text = text_of(name)
        if text and re.search(r"\bnode(\.exe)?\b", text, re.IGNORECASE):
            violations.append(f"thin Windows entry must not reference Node: {name}")


def validate_linux_scripts(entries: dict[str, Entry], platform: str, violations: list[str]) -> None:
    for name in ("install-connector.sh", "connector.sh"):
        entry = entries.get(name)
        if entry is None:
            continue
        if entry.mode & 0o111 == 0:
            violations.append(f"{name} is not executable")
    report = entries.get("install-connector.sh")
    if report is not None:
        text = report.path.read_text(encoding="utf-8", errors="replace")
        for needle in ("FEEDSTOCK_CONNECTOR_BOOTSTRAP", "SHA256SUMS", "RELEASE-INFO", "--no-install-system-ca", "ca", "trust", "feedstock-connector-agent"):
            if needle not in text:
                violations.append(f"install-connector.sh missing expected content: {needle}")
    connector = entries.get("connector.sh")
    if connector is not None:
        text = connector.path.read_text(encoding="utf-8", errors="replace")
        for needle in ("FEEDSTOCK_CONNECTOR_CONTROL_ENTRY", "FEEDSTOCK_CONNECTOR_INSTALL_DIR", "app/bin/feedstock-connector"):
            if needle not in text:
                violations.append(f"connector.sh missing expected content: {needle}")


def validate_package(root: Path, platform_arg: str | None, args: argparse.Namespace) -> tuple[list[str], str, dict[str, Entry], int]:
    violations: list[str] = []
    entries = collect_entries(root, violations)
    auto = detect_platform(entries)
    platform = platform_arg or auto
    if platform_arg and platform_arg != auto:
        violations.append(f"explicit platform {platform_arg} does not match package contents (detected {auto})")
    if platform not in ("linux", "container", "windows"):
        violations.append(f"unknown platform: {platform}")
        return violations, platform, entries, sum(entry.size for entry in entries.values())

    for rel in sorted(entries):
        check_relative(rel, platform, violations)

    required = set(WINDOWS_REQUIRED) if platform == "windows" else set(LINUX_REQUIRED) | (CONTAINER_EXTRA if platform == "container" else set())
    for rel in sorted(required):
        if rel not in entries:
            violations.append(f"missing required file: {rel}")
    for rel in sorted(set(entries) - required):
        violations.append(f"unexpected file in {platform} package: {rel}")
    expected_count = EXPECTED_FILE_COUNTS[platform]
    if len(entries) != expected_count:
        violations.append(f"{platform} package must contain exactly {expected_count} files, got {len(entries)}")

    release = validate_release_info(root, platform, violations)
    validate_sha256sums(root, entries, violations)
    validate_binaries(root, entries, platform, release, violations)
    validate_text(entries, violations)
    if platform == "windows":
        validate_windows_scripts(entries, violations)
    else:
        validate_linux_scripts(entries, platform, violations)
    if platform == "container":
        validate_container_manifest(root, entries, release, violations)

    total = sum(entry.size for entry in entries.values())
    max_bytes = args.max_bytes if args.max_bytes is not None else DEFAULT_MAX_BYTES[platform]
    if total > max_bytes:
        violations.append(f"package too large: {total} bytes > {max_bytes} (platform {platform})")
    return violations, platform, entries, total


def print_result(violations: list[str], platform: str, files: int, total: int) -> int:
    if violations:
        print("connector package check failed:", file=sys.stderr)
        for violation in violations:
            print(f"  - {violation}", file=sys.stderr)
        return 1
    print(f"connector package check passed: {files} files, {total} bytes, platform {platform}")
    return 0


def main(argv: list[str]) -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    source = parser.add_mutually_exclusive_group(required=True)
    source.add_argument("--dir", type=Path, help="unpacked package root directory")
    source.add_argument("--archive", type=Path, help="package archive (.tar.gz/.tgz/.zip)")
    parser.add_argument("--platform", choices=("linux", "container", "windows"), help="expected package platform (auto-detected by default)")
    parser.add_argument("--require-binaries", action="store_true", help="require the two connector binaries (always validated)")
    parser.add_argument("--require-sha256sums", action="store_true", help="require and validate SHA256SUMS (always validated)")
    parser.add_argument("--max-bytes", type=int, default=None, help="package size ceiling in bytes (default per platform)")
    args = parser.parse_args(argv)

    if args.dir is not None:
        if not args.dir.is_dir():
            parser.error(f"not a directory: {args.dir}")
        violations, platform, entries, total = validate_package(args.dir.resolve(), args.platform, args)
        return print_result(violations, platform, len(entries), total)

    if not args.archive.is_file():
        parser.error(f"not a file: {args.archive}")
    violations: list[str] = []
    with tempfile.TemporaryDirectory(prefix="connector-pkg-check-") as tmp:
        root = Path(tmp)
        try:
            extract_archive(args.archive, root, violations)
        except (OSError, tarfile.TarError, zipfile.BadZipFile, ValueError) as exc:
            print(f"connector package check failed: {exc}", file=sys.stderr)
            return 1
        pkg_violations, platform, entries, total = validate_package(root, args.platform, args)
        return print_result(violations + pkg_violations, platform, len(entries), total)


if __name__ == "__main__":
    raise SystemExit(main(sys.argv[1:]))
