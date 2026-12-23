#!/usr/bin/env python3
"""提交前自检：校验 ingest-request JSON 的字段约束、本地 content_hash 与疑似凭据。

用法:
  python3 check_ingest_request.py <request.json>
  python3 check_ingest_request.py --help

前置条件：Python 3.8+，仅标准库；只读、不联网、不需要任何真实凭据。真实接入应使用连接器主机
上的可读 local_disk_path（独立包/Windows 使用绝对路径；容器安装形态按当前工作目录解析相对路径，
并由控制入口复制宿主普通可读文件到任务临时目录、改写请求后提交）；相对路径按当前工作目录解析，
仅适用于本地自检。本脚本不能替代服务端裁决：
不检查项目历史密级（project_max_classification、已有路径密级继承）、归属与权限、连接器在线、
discoverability、快照 hash 或中心/连接器版本。
契约事实源：spec/schemas/ingest-request.json、spec/canonicalization.md 与数据治理规范。
退出码：0 通过；1 请求字段、hash 或凭据形态有问题；2 用法错误、文件不可读或 JSON 解析失败。
"""
from __future__ import annotations

import hashlib
import json
import re
import sys
from pathlib import Path

USAGE = """用法:
  python3 check_ingest_request.py <request.json>
  python3 check_ingest_request.py --help

只读、不联网，校验 ingest-request 的字段/长度/路径/标签/密级约束、files 非空、
content_hash 格式及与 local_disk_path 实际内容的 SHA-256，并扫描请求文本中的疑似凭据。
真实接入应使用连接器主机上的可读 local_disk_path（独立包/Windows 使用绝对路径；容器安装形态
按当前工作目录解析相对路径，并由控制入口复制宿主普通可读文件到任务临时目录、改写请求后提交）；
相对路径按当前工作目录解析，仅适用于本地自检。
退出码：0 通过；1 校验问题；2 用法/读取/JSON 解析错误。"""

SHA256_RE = re.compile(r"^[a-f0-9]{64}$")
TOP_KEYS = {"schema_version", "project", "files"}
PROJECT_KEYS = {"name", "summary", "tags"}
FILE_KEYS = {"path", "local_disk_path", "summary", "content_hash", "classification"}
SECRET_PATTERNS = (
    ("PAT 形态", re.compile(r"fspat_[A-Za-z0-9_-]{12,}")),
    ("连接器凭据形态", re.compile(r"fsc_[A-Za-z0-9_-]{12,}")),
    ("私钥 PEM", re.compile(r"-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----")),
    ("云访问密钥形态", re.compile(r"\b(?:AKIA|ASIA)[0-9A-Z]{16}\b")),
    ("GitHub token 形态", re.compile(r"\bgh[pousr]_[A-Za-z0-9]{20,}\b")),
)


def _stdout_utf8() -> None:
    for stream in (sys.stdout, sys.stderr):
        reconfigure = getattr(stream, "reconfigure", None)
        if reconfigure is not None:
            try:
                reconfigure(encoding="utf-8")
            except (OSError, ValueError):
                pass


def codepoints(value: str) -> int:
    return len(value)


def valid_project_name(value: object) -> bool:
    return (
        isinstance(value, str)
        and 1 <= codepoints(value) <= 200
        and value not in (".", "..")
        and "/" not in value
        and "\x00" not in value
    )


def valid_path(value: object) -> bool:
    if not isinstance(value, str) or not (1 <= codepoints(value) <= 4096) or "\x00" in value:
        return False
    if value.startswith("/") or value.endswith("/"):
        return False
    return all(segment not in ("", ".", "..") for segment in value.split("/"))


def valid_text(value: object, max_len: int) -> bool:
    return isinstance(value, str) and 1 <= codepoints(value) <= max_len and "\x00" not in value


def valid_tag(value: object) -> bool:
    return isinstance(value, str) and 1 <= codepoints(value) <= 64 and "\x00" not in value


def scan_secrets(raw_text: str, errors: list[str]) -> None:
    for label, pattern in SECRET_PATTERNS:
        if pattern.search(raw_text):
            errors.append(f"请求文本疑似包含{label}；请移除凭据/私钥后再提交（为安全起见不显示匹配内容）")


def check_request(request_path: Path) -> tuple[list[str], list[str], int]:
    errors: list[str] = []
    notes: list[str] = []

    try:
        raw_text = request_path.read_text(encoding="utf-8")
    except OSError as exc:
        raise UsageError(f"无法读取请求文件: {exc}") from exc

    scan_secrets(raw_text, errors)

    try:
        request = json.loads(raw_text)
    except json.JSONDecodeError as exc:
        raise UsageError(f"无法解析 JSON: {exc}") from exc

    if not isinstance(request, dict):
        errors.append("顶层必须是 JSON 对象")
        return errors, notes, 0

    for key in sorted(set(request) - TOP_KEYS):
        errors.append(f"顶层未知字段: {key}（只允许 {sorted(TOP_KEYS)}）")
    if request.get("schema_version") != "1":
        errors.append('schema_version 必须是字符串 "1"')

    project = request.get("project")
    if not isinstance(project, dict):
        errors.append("project 必须是对象")
    else:
        for key in sorted(set(project) - PROJECT_KEYS):
            errors.append(f"project 未知字段: {key}（只允许 {sorted(PROJECT_KEYS)}）")
        if not valid_project_name(project.get("name")):
            errors.append('project.name 必须是 1..200 码点、非 "."/".."、不含 "/" 或 NUL 的字符串')
        if not valid_text(project.get("summary"), 4096):
            errors.append("project.summary 必须是 1..4096 码点且不含 NUL 的字符串")
        tags = project.get("tags")
        if not isinstance(tags, list):
            errors.append("project.tags 必须是数组")
        else:
            if len(tags) > 10:
                errors.append("project.tags 在本机接入接口最多 10 个（中心上限 128；本地接入以 10 为准）")
            if not tags:
                notes.append("project.tags 为空：建议给出 2–8 个用户会输入的短别名，并同时写进摘要")
            for index, tag in enumerate(tags):
                if not valid_tag(tag):
                    errors.append(f"project.tags[{index}] 必须是 1..64 码点且不含 NUL 的字符串")

    files = request.get("files")
    if not isinstance(files, list) or not files:
        errors.append("files 必须是非空数组（空列表会被拒绝: ingest.empty_files）")
        files = []

    seen_paths: dict[str, int] = {}
    for index, entry in enumerate(files):
        label = f"files[{index}]"
        if not isinstance(entry, dict):
            errors.append(f"{label} 必须是对象")
            continue
        for key in sorted(set(entry) - FILE_KEYS):
            errors.append(f"{label} 未知字段: {key}（只允许 {sorted(FILE_KEYS)}）")

        path = entry.get("path")
        if not valid_path(path):
            errors.append(f"{label}.path 必须是相对 POSIX 路径（1..4096 码点、无前导/尾随 /、无空段或 ./.. 段、无 NUL）")
        elif path in seen_paths:
            errors.append(f"{label}.path 与 files[{seen_paths[path]}] 重复: {path}")
        else:
            seen_paths[path] = index

        local = entry.get("local_disk_path")
        if not (isinstance(local, str) and 1 <= codepoints(local) <= 4096):
            errors.append(f"{label}.local_disk_path 必须是 1..4096 码点的字符串")
        if not valid_text(entry.get("summary"), 4096):
            errors.append(f"{label}.summary 必须是 1..4096 码点且不含 NUL 的字符串")

        digest = entry.get("content_hash")
        digest_ok = isinstance(digest, str) and SHA256_RE.match(digest) is not None
        if not digest_ok:
            errors.append(f"{label}.content_hash 必须是 64 位小写十六进制 SHA-256")

        if "classification" in entry:
            cls = entry["classification"]
            if cls not in ("L1", "L2"):
                errors.append(f"{label}.classification 只允许 L1/L2（L3/L4 等会被拒绝）")
        else:
            notes.append(f"{label} 未指定 classification：新路径默认 L2；已有路径沿用原密级")

        if isinstance(local, str) and local and digest_ok:
            source = Path(local)
            if not source.is_absolute():
                source = Path.cwd() / source
            try:
                data = source.read_bytes()
            except OSError:
                errors.append(f"{label}.local_disk_path 不存在或不可读: {local}")
            else:
                actual = hashlib.sha256(data).hexdigest()
                if actual != digest:
                    errors.append(f"{label}.content_hash 与本地文件不符（实际 {actual}）")

    return errors, notes, len(files)


class UsageError(Exception):
    pass


def main(argv: list[str]) -> int:
    _stdout_utf8()
    if not argv:
        print(USAGE, file=sys.stderr)
        return 2
    if argv[0] in ("-h", "--help"):
        print(USAGE)
        return 0
    if len(argv) != 1:
        print(USAGE, file=sys.stderr)
        return 2

    request_path = Path(argv[0])
    try:
        errors, notes, file_count = check_request(request_path)
    except UsageError as exc:
        print(f"[FAIL] {exc}", file=sys.stderr)
        return 2

    for note in notes:
        print(f"[INFO] {note}")

    if errors:
        print(f"[FAIL] {len(errors)} 个问题:", file=sys.stderr)
        for error in errors:
            print(f"  - {error}", file=sys.stderr)
        return 1

    print(f"[OK] 结构与字段约束通过；{file_count} 个文件的 content_hash 与本地文件一致。")
    print("[提示] 仍需确认：PAT 属于数据/项目所属账户、连接器在线、已有路径密级未变、新文件密级不超过项目最高密级、discoverability 计划。")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
