#!/usr/bin/env bash
# 构建并打包 feedstock-mcp（Linux tar.gz、Windows zip），并验证解压后的包。
#
# 用法：
#   bash scripts/package-mcp.sh [--out-dir <dir>] [--targets <list>] [--skip-smoke]
#
#   --out-dir <dir>   产物输出目录；默认 tmp/mcp-package（仓库内，gitignore）。
#   --targets <list>  逗号分隔的目标平台；默认 linux/amd64,windows/amd64,linux/arm64；
#                     支持 linux/amd64、windows/amd64、linux/arm64。
#   --skip-smoke      跳过 fake 中心四工具冒烟（仍执行结构/哈希、--help/--version 与
#                     离线 stdio initialize + tools/list）。
#   -h, --help        显示本说明。
#
# 行为：
#   - 以 CGO_ENABLED=0 交叉构建 ./src/cmd/feedstock-mcp；版本取自 src/mcp/assets/server.json，
#     并与 spec/mcp/server.json、解压后二进制的 --version 校验一致。
#   - 每个平台包包含二进制、README.md（src/mcp/README.md）、BUILD-INFO.json 与 examples/ 示例；
#     不包含源码、测试、构建缓存、PAT、CA 私钥、原文或测试夹具。
#   - 解包校验：文件清单与权限、文件哈希、BUILD-INFO、ELF/PE 架构、README 链接与关键内容、
#     示例、秘密与本机绝对路径扫描。
#   - 主机可运行目标：--version、--help、离线 stdio initialize/tools/list/ping、配置退出码检查；
#     Linux 主机默认再用临时 TLS fake 中心/连接器跑 search/get_project/request_access/download_file 冒烟。
#   - 可重复执行：开始前清理旧 stage/unpacked/冒烟临时目录与旧产物；失败非零退出；不打印秘密。
#
# 产物：<out-dir>/feedstock-mcp-<version>-<os>-<arch>.tar.gz（Linux）或 .zip（Windows）；
#       验证摘要写入 <out-dir>/package-info.txt；冒烟日志写入 <out-dir>/smoke-mcp.log（无秘密）。
# 依赖：bash、Go 1.23+、Python 3.8+；冒烟另需 openssl 生成临时自签证书（仅打包验证用，不是产品运行时依赖）。
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/lib.sh
source "$SCRIPT_DIR/lib.sh"

OUT_DIR="$ROOT/tmp/mcp-package"
TARGETS="linux/amd64,windows/amd64,linux/arm64"
SKIP_SMOKE=0

usage() {
  awk 'NR == 1 { next } /^#/ { sub(/^# ?/, ""); print; next } { exit }' "${BASH_SOURCE[0]}"
}

while [ $# -gt 0 ]; do
  case "$1" in
    --out-dir)
      [ $# -ge 2 ] || { echo "package-mcp: --out-dir 需要参数" >&2; usage >&2; exit 2; }
      OUT_DIR="$2"
      shift 2
      ;;
    --out-dir=*)
      OUT_DIR="${1#--out-dir=}"
      shift
      ;;
    --targets)
      [ $# -ge 2 ] || { echo "package-mcp: --targets 需要参数" >&2; usage >&2; exit 2; }
      TARGETS="$2"
      shift 2
      ;;
    --targets=*)
      TARGETS="${1#--targets=}"
      shift
      ;;
    --skip-smoke) SKIP_SMOKE=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "package-mcp: 未知参数: $1" >&2; usage >&2; exit 2 ;;
  esac
done

[ -n "$OUT_DIR" ] || { echo "package-mcp: --out-dir 不能为空" >&2; exit 2; }
[ -n "$TARGETS" ] || { echo "package-mcp: --targets 不能为空" >&2; exit 2; }
case "$OUT_DIR" in
  /*) ;;
  *) OUT_DIR="$(pwd)/$OUT_DIR" ;;
esac

require_cmd go python3
if [ "$SKIP_SMOKE" -eq 0 ]; then
  require_cmd openssl
fi

# 解析目标并拒绝不支持的平台/重复项。
IFS=',' read -r -a target_arr <<< "$TARGETS"
[ "${#target_arr[@]}" -gt 0 ] || { echo "package-mcp: --targets 未指定任何平台" >&2; exit 2; }
seen_targets=" "
for t in "${target_arr[@]}"; do
  case "$t" in
    linux/amd64|linux/arm64|windows/amd64) ;;
    *) echo "package-mcp: 不支持的 --targets 目标: $t（支持 linux/amd64、windows/amd64、linux/arm64）" >&2; exit 2 ;;
  esac
  case "$seen_targets" in
    *" $t "*) echo "package-mcp: --targets 存在重复目标: $t" >&2; exit 2 ;;
  esac
  seen_targets="${seen_targets}${t} "
done

mkdir -p "$OUT_DIR" || die "无法创建输出目录"
OUT_DIR="$(cd "$OUT_DIR" && pwd -P)"
if [ "$OUT_DIR" = "/" ] || [ "$OUT_DIR" = "$ROOT" ] || { [ -n "${HOME:-}" ] && [ "$OUT_DIR" = "$HOME" ]; }; then
  die "拒绝使用不安全的输出目录: $OUT_DIR"
fi

BUILD_ROOT="$OUT_DIR/.build"
STAGE_ROOT="$OUT_DIR/.stage"
UNPACK_ROOT="$OUT_DIR/unpacked"
SMOKE_ROOT="$OUT_DIR/.smoke"

# 清理旧产物/临时目录，避免脏文件混入。
rm -rf "$BUILD_ROOT" "$STAGE_ROOT" "$UNPACK_ROOT" "$SMOKE_ROOT"
rm -f "$OUT_DIR"/feedstock-mcp-*.tar.gz "$OUT_DIR"/feedstock-mcp-*.zip
rm -f "$OUT_DIR/package-info.txt" "$OUT_DIR/smoke-mcp.log"
mkdir -p "$STAGE_ROOT"

VERSION="$(python3 - "$ROOT/src/mcp/assets/server.json" <<'PY'
import json, re, sys
path = sys.argv[1]
try:
    doc = json.load(open(path, encoding="utf-8"))
    version = doc["initialize_result"]["serverInfo"]["version"]
except Exception:
    print("", end="")
    sys.exit(1)
if not isinstance(version, str) or not re.fullmatch(r"[0-9A-Za-z][0-9A-Za-z._+-]{0,63}", version):
    sys.exit(1)
print(version)
PY
)" || die "无法从 src/mcp/assets/server.json 读取版本"
[ -n "$VERSION" ] || die "src/mcp/assets/server.json 中的版本为空"

COMMIT="$(git -C "$ROOT" rev-parse HEAD 2>/dev/null || echo unknown)"
if [ "$COMMIT" = "unknown" ]; then
  warn "无法读取 git commit；BUILD-INFO 将记录 unknown"
fi
SOURCE_DIRTY=false
if [ -n "$(git -C "$ROOT" status --porcelain --untracked-files=normal 2>/dev/null || true)" ]; then
  SOURCE_DIRTY=true
fi

BUILT_AT="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
BUILD_EPOCH="$(date -u +%s)"
GO_VERSION="$(go env GOVERSION 2>/dev/null || true)"
[ -n "$GO_VERSION" ] || die "无法读取 Go 版本（go env GOVERSION）"

# 交叉构建各目标二进制到 stage。
for target in "${target_arr[@]}"; do
  os="${target%/*}"
  arch="${target#*/}"
  pkg="feedstock-mcp-${VERSION}-${os}-${arch}"
  stage="$STAGE_ROOT/$pkg"
  bin="feedstock-mcp"
  [ "$os" = "windows" ] && bin="feedstock-mcp.exe"
  mkdir -p "$stage"
  log "构建 ${os}/${arch}（${bin}）..."
  if ! ( cd "$ROOT" && CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath -buildvcs=false -mod=readonly -ldflags='-s -w' -o "$stage/$bin" ./src/cmd/feedstock-mcp ); then
    die "Go 构建失败: ${os}/${arch}"
  fi
  [ -s "$stage/$bin" ] || die "构建产物为空: ${os}/${arch}"
done

# Python 负责 staging 公共文件、压缩、解包校验、运行时/协议/冒烟验证与摘要输出。
python3 - "$ROOT" "$OUT_DIR" "$VERSION" "$COMMIT" "$SOURCE_DIRTY" "$BUILT_AT" "$BUILD_EPOCH" "$GO_VERSION" "$SKIP_SMOKE" "$TARGETS" <<'PY'
from __future__ import annotations

import gzip
import hashlib
import http.server
import json
import os
import platform
import posixpath
import re
import secrets
import shutil
import ssl
import stat
import subprocess
import sys
import tarfile
import threading
import time
import urllib.parse
import uuid
import zipfile
from collections import Counter
from datetime import datetime, timedelta, timezone
from pathlib import Path, PurePosixPath
from typing import Any, Dict, Iterable, List, Optional, Tuple

ROOT = Path(sys.argv[1]).resolve()
OUT_DIR = Path(sys.argv[2]).resolve()
VERSION = sys.argv[3]
COMMIT = sys.argv[4]
SOURCE_DIRTY = sys.argv[5] == "true"
BUILT_AT = sys.argv[6]
BUILD_EPOCH = int(sys.argv[7])
GO_VERSION = sys.argv[8]
SKIP_SMOKE = sys.argv[9] == "1"
TARGETS = [tuple(item.split("/", 1)) for item in sys.argv[10].split(",") if item]

PACKAGE = "feedstock-mcp"
ALLOWED_TARGETS = {("linux", "amd64"), ("linux", "arm64"), ("windows", "amd64")}
BINARY_NAME = {"linux": "feedstock-mcp", "windows": "feedstock-mcp.exe"}
EXPECTED_README_FLAGS = [
    "--transport",
    "--center-url",
    "--pat-file",
    "--ca-file",
    "--download-dir",
    "--listen",
    "--tls-cert",
    "--tls-key",
    "--allowed-origin",
    "--max-download-bytes",
]
EXPECTED_FILES_COMMON = [
    "README.md",
    "examples/http.env.example",
    "examples/mcp-client.example.json",
    "examples/stdio.env.example",
]
EXPECTED_BUILD_INFO_KEYS = {
    "schema_version",
    "package",
    "version",
    "commit",
    "source_dirty",
    "built_at",
    "platform",
    "arch",
    "go_version",
    "protocol_versions",
    "default_protocol_version",
    "entry",
    "build",
    "binary",
    "files",
}
BUILD_STAGE_ROOT = OUT_DIR / ".stage"
UNPACK_ROOT = OUT_DIR / "unpacked"
SMOKE_ROOT = OUT_DIR / ".smoke"

STDIO_ENV_EXAMPLE = """# feedstock-mcp stdio 示例环境变量（占位值；不要提交真实 PAT 或私钥）
# 启动参数优先于环境变量；PAT 文件优先于 FEEDSTOCK_MCP_PAT。
# 中心源站地址：必须是 https://，不得含路径、查询或片段。
FEEDSTOCK_CENTER_URL=https://localhost:8443
# 部署 CA（PEM）：设置后只信任该文件中的证书；未设置时使用系统信任根。
FEEDSTOCK_MCP_CA_FILE=/opt/feedstock-mcp/ca.crt
# 专用下载目录：不存在时由进程以 0700 创建；已存在时须属当前用户且权限恰为 0700。
FEEDSTOCK_MCP_DOWNLOAD_DIR=/var/lib/feedstock-mcp/downloads
# PAT 文件（建议 0600）：与 FEEDSTOCK_MCP_PAT 二选一，同时存在时只使用文件。
FEEDSTOCK_MCP_PAT_FILE=/etc/feedstock-mcp/pat
# PAT 环境变量占位（不要在此写真实值）：
# FEEDSTOCK_MCP_PAT=fspat_<paste-your-token>
# 单文件下载上限（字节），默认 1 GiB：
# FEEDSTOCK_MCP_MAX_DOWNLOAD_BYTES=1073741824
"""

HTTP_ENV_EXAMPLE = """# feedstock-mcp Streamable HTTP 示例环境变量（占位值；不要提交真实 PAT 或私钥）
# HTTP 模式不使用启动期 PAT；每个 POST /mcp 请求自带 Authorization: Bearer <PAT>。
FEEDSTOCK_MCP_TRANSPORT=http
FEEDSTOCK_CENTER_URL=https://localhost:8443
FEEDSTOCK_MCP_CA_FILE=/opt/feedstock-mcp/ca.crt
FEEDSTOCK_MCP_DOWNLOAD_DIR=/var/lib/feedstock-mcp/downloads
# 默认只监听回环（本机明文 HTTP 可用于调试）。非回环监听必须同时提供证书与私钥：
FEEDSTOCK_MCP_LISTEN=127.0.0.1:8765
# 直接对外监听示例（按实际地址与证书 SAN 配置）：
# FEEDSTOCK_MCP_LISTEN=0.0.0.0:8765
# FEEDSTOCK_MCP_TLS_CERT=/opt/feedstock-mcp/mcp.crt
# FEEDSTOCK_MCP_TLS_KEY=/opt/feedstock-mcp/mcp.key
# 空值表示拒绝任何带 Origin 的请求；仅当确有需要时显式列出源（不提供 CORS）：
# FEEDSTOCK_MCP_ALLOWED_ORIGINS=https://agent.example.internal
"""

CLIENT_EXAMPLE = {
    "mcpServers": {
        "feedstock_mcp": {
            "command": "/opt/feedstock-mcp/feedstock-mcp",
            "args": [
                "--center-url",
                "https://localhost:8443",
                "--ca-file",
                "/opt/feedstock-mcp/ca.crt",
                "--download-dir",
                "/var/lib/feedstock-mcp/downloads",
                "--pat-file",
                "/etc/feedstock-mcp/pat",
            ],
        }
    }
}

# 与 spec/mcp/examples 一致的合成标识；仅用于 fake 中心冒烟，不含真实数据。
SMOKE_USER_ID = "2a3b4c5d-6e7f-4809-9a1b-2c3d4e5f6a7b"
SMOKE_OWNER_ID = "1f2e3d4c-5b6a-4798-8a9b-0c1d2e3f4a5b"
SMOKE_PROJECT_ID = "0b6f3c2e-5f0a-4d1e-9a77-2c8f1d4b6e01"
SMOKE_FILE_ID = "9c8b7a65-4321-4fed-8cba-0123456789ab"
SMOKE_CONNECTOR_ID = "6a1d2c3b-4e5f-4a6b-8c7d-9e0f1a2b3c4d"
SMOKE_GRANT_ID = "4d5e6f70-8a9b-4c1d-9e2f-3a4b5c6d7e8f"

SECRET_PATTERNS: List[Tuple[str, re.Pattern]] = [
    ("PAT 形态", re.compile(r"fspat_[A-Za-z0-9_-]{12,}")),
    ("连接器凭据形态", re.compile(r"fsc_[A-Za-z0-9_-]{12,}")),
    ("私钥 PEM", re.compile(r"-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----")),
    ("云访问密钥形态", re.compile(r"\b(?:AKIA|ASIA)[0-9A-Z]{16}\b")),
    ("GitHub token 形态", re.compile(r"\bgh[pousr]_[A-Za-z0-9]{20,}\b")),
    ("长 Bearer token 形态", re.compile(r"Authorization:\s*Bearer\s+[A-Za-z0-9._~+/=-]{24,}")),
    ("JWT 形态", re.compile(r"\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b")),
]

HOST_PATH_PATTERNS: List[Tuple[str, re.Pattern]] = [
    ("用户主目录", re.compile(r"/home/[A-Za-z0-9._-]+")),
    ("macOS 用户目录", re.compile(r"/Users/[A-Za-z0-9._-]+")),
    ("root 目录", re.compile(r"/root/")),
    ("挂载目录", re.compile(r"/mnt/[A-Za-z0-9._-]+")),
    ("工作区目录", re.compile(r"/workspace/")),
    ("临时目录", re.compile(r"(?<![A-Za-z0-9_])/(?:tmp|var/tmp)/")),
    ("Windows 用户目录", re.compile(r"[A-Za-z]:[/\\]Users[/\\]", re.IGNORECASE)),
    ("仓库绝对路径", re.compile(re.escape(str(ROOT)))),
    ("仓库父目录", re.compile(re.escape(str(ROOT.parent)))),
]

LINK_RE = re.compile(r"(!?)\[([^\]]*)\]\(([^)]*)\)")
INLINE_CODE_RE = re.compile(r"`[^`]*`")
SKIP_LINK_PREFIXES = ("#", "http://", "https://", "mailto:", "tel:", "data:")


class PackageError(Exception):
    pass


def fail(message: str) -> None:
    raise PackageError(message)


def check(condition: bool, message: str) -> None:
    if not condition:
        fail(message)


def rel_path(path: Path) -> str:
    try:
        return path.resolve().relative_to(ROOT).as_posix()
    except ValueError:
        return str(path)


def info(message: str) -> None:
    print(f"    {message}")


def ok(message: str) -> None:
    print(f"[OK] {message}")


def heading(message: str) -> None:
    print(f"\n== {message} ==")


def sha256_hex(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def load_json(path: Path) -> Any:
    try:
        return json.loads(path.read_text(encoding="utf-8"))
    except Exception as exc:
        fail(f"无法解析 JSON: {rel_path(path)}（{type(exc).__name__}）")


# ---------------------------------------------------------------------------
# 契约与期望值（打包前校验仓库内元数据一致）
# ---------------------------------------------------------------------------
def load_expected() -> Dict[str, Any]:
    assets_server = load_json(ROOT / "src/mcp/assets/server.json")
    spec_server = load_json(ROOT / "spec/mcp/server.json")
    assets_version = assets_server.get("initialize_result", {}).get("serverInfo", {}).get("version")
    spec_version = spec_server.get("initialize_result", {}).get("serverInfo", {}).get("version")
    check(assets_version == VERSION, "src/mcp/assets/server.json 版本与打包版本不一致")
    check(spec_version == VERSION, "spec/mcp/server.json 版本与打包版本不一致")
    check(assets_server == spec_server, "src/mcp/assets/server.json 与 spec/mcp/server.json 不一致")
    protocols = spec_server.get("protocol_versions")
    check(protocols == ["2025-11-25", "2025-06-18"], "协议版本集合与预期不一致")
    expected_tools = load_json(ROOT / "spec/mcp/tools.json")
    tool_names = [tool.get("name") for tool in expected_tools.get("tools", [])]
    check(
        tool_names
        == [
            "feedstock_search_projects",
            "feedstock_get_project",
            "feedstock_request_access",
            "feedstock_download_file",
        ],
        "spec/mcp/tools.json 工具集合与预期不一致",
    )
    return {
        "initialize_result": spec_server["initialize_result"],
        "tools": expected_tools,
        "protocol_versions": protocols,
        "default_protocol_version": spec_server["default_protocol_version"],
    }


# ---------------------------------------------------------------------------
# README 链接改写：包内不携带仓库文档；把仓库相对链接转成代码路径引用
# ---------------------------------------------------------------------------
def split_inline_code(line: str) -> List[Tuple[bool, str]]:
    parts: List[Tuple[bool, str]] = []
    last = 0
    for match in INLINE_CODE_RE.finditer(line):
        if match.start() > last:
            parts.append((False, line[last : match.start()]))
        parts.append((True, match.group(0)))
        last = match.end()
    if last < len(line):
        parts.append((False, line[last:]))
    return parts


def parse_link_raw(raw: str) -> Tuple[str, str]:
    stripped = raw.strip()
    if not stripped:
        return "", ""
    if stripped.startswith("<") and ">" in stripped:
        end = stripped.index(">")
        return stripped[1:end], stripped[end + 1 :]
    pieces = stripped.split(None, 1)
    return pieces[0], (" " + pieces[1] if len(pieces) > 1 else "")


def replace_repo_link(bang: str, text: str, raw: str, repo_dir: str) -> str:
    original = f"{bang}[{text}]({raw})"
    target, _rest = parse_link_raw(raw)
    if not target or target.startswith(SKIP_LINK_PREFIXES) or target.startswith("/"):
        return original
    if any(ch in target for ch in "{}<>$"):
        return original
    path_part = target.split("#", 1)[0].split("?", 1)[0]
    if not path_part:
        return original
    decoded = urllib.parse.unquote(path_part)
    repo_target = posixpath.normpath(posixpath.join(repo_dir, decoded))
    check(
        repo_target != ".." and not repo_target.startswith("../") and not repo_target.startswith("/"),
        f"README 相对链接越出仓库: {target!r}",
    )
    trailing = "/" if path_part.endswith("/") else ""
    display = repo_target + trailing
    text_stripped = text.strip()
    if not bang and (
        text_stripped in (path_part.strip(), decoded, repo_target, display)
        or text_stripped.rstrip("/") == posixpath.basename(repo_target.rstrip("/"))
    ):
        return f"`{display}`"
    if bang:
        return original
    return f"{text}（仓库路径 `{display}`）"


def rewrite_readme_links(text: str, repo_dir: str) -> str:
    out: List[str] = []
    in_fence = False
    fence = ""
    for line in text.splitlines(keepends=True):
        stripped = line.lstrip()
        if not in_fence and (stripped.startswith("```") or stripped.startswith("~~~")):
            in_fence = True
            fence = stripped[:3]
            out.append(line)
            continue
        if in_fence:
            if stripped.startswith(fence):
                in_fence = False
            out.append(line)
            continue
        chunks: List[str] = []
        for is_code, part in split_inline_code(line):
            if is_code:
                chunks.append(part)
            else:
                chunks.append(
                    LINK_RE.sub(
                        lambda m: replace_repo_link(m.group(1), m.group(2), m.group(3), repo_dir),
                        part,
                    )
                )
        out.append("".join(chunks))
    return "".join(out)


def check_markdown_links_resolve(root: Path, text: str, label: str) -> None:
    in_fence = False
    fence = ""
    for lineno, line in enumerate(text.splitlines(), start=1):
        stripped = line.lstrip()
        if not in_fence and (stripped.startswith("```") or stripped.startswith("~~~")):
            in_fence = True
            fence = stripped[:3]
            continue
        if in_fence:
            if stripped.startswith(fence):
                in_fence = False
            continue
        for chunk_is_code, chunk in split_inline_code(line):
            if chunk_is_code:
                continue
            for match in LINK_RE.finditer(chunk):
                raw = match.group(3).strip()
                if not raw or raw.startswith(SKIP_LINK_PREFIXES):
                    continue
                if any(ch in raw for ch in "{}<>$"):
                    continue
                target = urllib.parse.unquote(raw.split("#", 1)[0].split("?", 1)[0])
                if not target or target.startswith("/"):
                    continue
                resolved = (root / target).resolve()
                try:
                    resolved.relative_to(root.resolve())
                except ValueError:
                    fail(f"{label}:{lineno}: 包内链接越出目录")
                check(resolved.exists(), f"{label}:{lineno}: 包内链接目标不存在")


# ---------------------------------------------------------------------------
# 机密与本机路径扫描
# ---------------------------------------------------------------------------
def scan_text_for_secrets(path: Path, label: str) -> None:
    text = path.read_text(encoding="utf-8", errors="replace")
    for name, pattern in SECRET_PATTERNS + HOST_PATH_PATTERNS:
        if pattern.search(text):
            fail(f"{label}: 疑似包含{name}（已拒绝打包；不输出匹配内容）")


def scan_binary_for_leaks(path: Path, label: str) -> None:
    data = path.read_bytes()
    checks = [
        ("仓库绝对路径", str(ROOT).encode()),
        ("仓库父目录", str(ROOT.parent).encode()),
        ("用户主目录", b"/home/"),
        ("Windows 用户目录", b"C:\\Users\\"),
    ]
    for name, needle in checks:
        if needle and needle in data:
            fail(f"{label}: 二进制疑似包含{name}（已拒绝打包）")
    for name, pattern in (
        ("PAT 形态", re.compile(rb"fspat_[A-Za-z0-9_-]{12,}")),
        ("私钥 PEM", re.compile(rb"-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----")),
    ):
        if pattern.search(data):
            fail(f"{label}: 二进制疑似包含{name}（已拒绝打包）")


# ---------------------------------------------------------------------------
# staging 与压缩
# ---------------------------------------------------------------------------
def stage_common(stage: Path, os_name: str, arch: str, expected: Dict[str, Any]) -> None:
    bin_name = BINARY_NAME[os_name]
    bin_path = stage / bin_name
    check(bin_path.is_file() and bin_path.stat().st_size > 0, f"缺少构建产物: {bin_name}")
    os.chmod(bin_path, 0o755)

    readme_src = ROOT / "src/mcp/README.md"
    check(readme_src.is_file(), "缺少 src/mcp/README.md")
    readme = rewrite_readme_links(readme_src.read_text(encoding="utf-8"), "src/mcp")
    (stage / "README.md").write_text(readme, encoding="utf-8", newline="\n")
    os.chmod(stage / "README.md", 0o644)

    examples = stage / "examples"
    examples.mkdir(parents=True, exist_ok=True)
    (examples / "stdio.env.example").write_text(STDIO_ENV_EXAMPLE, encoding="utf-8", newline="\n")
    (examples / "http.env.example").write_text(HTTP_ENV_EXAMPLE, encoding="utf-8", newline="\n")
    (examples / "mcp-client.example.json").write_text(
        json.dumps(CLIENT_EXAMPLE, ensure_ascii=False, indent=2) + "\n", encoding="utf-8", newline="\n"
    )
    for name in ("stdio.env.example", "http.env.example", "mcp-client.example.json"):
        os.chmod(examples / name, 0o644)

    actual_files = sorted(
        path.relative_to(stage).as_posix() for path in stage.rglob("*") if path.is_file()
    )
    expected_files = sorted([bin_name] + EXPECTED_FILES_COMMON)
    check(actual_files == expected_files, f"staging 文件清单异常: {actual_files}")

    file_entries: List[Dict[str, Any]] = []
    for rel_file in actual_files:
        if rel_file == bin_name:
            continue
        data = (stage / rel_file).read_bytes()
        file_entries.append({"path": rel_file, "size_bytes": len(data), "sha256": sha256_hex(data)})
    bin_bytes = bin_path.read_bytes()
    build_info = {
        "schema_version": "1",
        "package": PACKAGE,
        "version": VERSION,
        "commit": COMMIT,
        "source_dirty": SOURCE_DIRTY,
        "built_at": BUILT_AT,
        "platform": os_name,
        "arch": arch,
        "go_version": GO_VERSION,
        "protocol_versions": expected["protocol_versions"],
        "default_protocol_version": expected["default_protocol_version"],
        "entry": "./src/cmd/feedstock-mcp",
        "build": {"cgo_enabled": False, "trimpath": True, "ldflags": "-s -w"},
        "binary": {"path": bin_name, "size_bytes": len(bin_bytes), "sha256": sha256_hex(bin_bytes)},
        "files": file_entries,
    }
    (stage / "BUILD-INFO.json").write_text(
        json.dumps(build_info, ensure_ascii=False, indent=2) + "\n", encoding="utf-8", newline="\n"
    )
    os.chmod(stage / "BUILD-INFO.json", 0o644)


def archive_name(pkg_name: str, os_name: str) -> str:
    return f"{pkg_name}.tar.gz" if os_name == "linux" else f"{pkg_name}.zip"


def write_tar_gz(stage: Path, pkg_name: str, archive: Path, bin_name: str) -> None:
    def entry_mode(path: Path) -> int:
        if path.is_dir():
            return 0o755
        return 0o755 if path.name == bin_name else 0o644

    paths = [stage] + sorted(stage.rglob("*"), key=lambda p: p.relative_to(stage).as_posix())
    with open(archive, "wb") as raw:
        with gzip.GzipFile(fileobj=raw, mode="wb", mtime=BUILD_EPOCH) as gz:
            with tarfile.open(fileobj=gz, mode="w", format=tarfile.PAX_FORMAT) as tf:
                for path in paths:
                    if path == stage:
                        arcname = pkg_name
                    else:
                        arcname = pkg_name + "/" + path.relative_to(stage).as_posix()
                    tarinfo = tf.gettarinfo(str(path), arcname=arcname)
                    tarinfo.mtime = BUILD_EPOCH
                    tarinfo.uid = 0
                    tarinfo.gid = 0
                    tarinfo.uname = ""
                    tarinfo.gname = ""
                    tarinfo.pax_headers = {}
                    tarinfo.mode = entry_mode(path)
                    if path.is_dir():
                        tf.addfile(tarinfo)
                    else:
                        with open(path, "rb") as handle:
                            tf.addfile(tarinfo, handle)


def write_zip(stage: Path, pkg_name: str, archive: Path, bin_name: str) -> None:
    build_utc = datetime.fromtimestamp(BUILD_EPOCH, tz=timezone.utc)
    if build_utc.year < 1980:
        build_utc = datetime(1980, 1, 1, tzinfo=timezone.utc)
    date_time = (build_utc.year, build_utc.month, build_utc.day, build_utc.hour, build_utc.minute, build_utc.second)

    def add(zf: zipfile.ZipFile, arcname: str, path: Optional[Path], mode: int, is_dir: bool) -> None:
        entry = zipfile.ZipInfo(arcname, date_time=date_time)
        entry.create_system = 3
        entry.compress_type = zipfile.ZIP_STORED if is_dir else zipfile.ZIP_DEFLATED
        entry.external_attr = (mode << 16) | (0x10 if is_dir else 0)
        if is_dir:
            zf.writestr(entry, b"")
        else:
            assert path is not None
            zf.writestr(entry, path.read_bytes())

    with zipfile.ZipFile(archive, "w", compression=zipfile.ZIP_DEFLATED, compresslevel=9) as zf:
        add(zf, pkg_name + "/", None, 0o40755, True)
        for path in sorted(stage.rglob("*"), key=lambda p: p.relative_to(stage).as_posix()):
            rel_file = path.relative_to(stage).as_posix()
            arcname = pkg_name + "/" + rel_file
            if path.is_dir():
                add(zf, arcname + "/", None, 0o40755, True)
            else:
                mode = 0o100755 if path.name == bin_name else 0o100644
                add(zf, arcname, path, mode, False)


def create_archive(stage: Path, pkg_name: str, os_name: str, bin_name: str) -> Path:
    archive = OUT_DIR / archive_name(pkg_name, os_name)
    if archive.exists():
        archive.unlink()
    if os_name == "linux":
        write_tar_gz(stage, pkg_name, archive, bin_name)
    else:
        write_zip(stage, pkg_name, archive, bin_name)
    check(archive.is_file() and archive.stat().st_size > 0, f"压缩包生成失败: {archive.name}")
    return archive


# ---------------------------------------------------------------------------
# 解包与包内容校验
# ---------------------------------------------------------------------------
def safe_target(base: Path, name: str) -> Path:
    pure = PurePosixPath(name)
    check(not name.startswith("/") and ".." not in pure.parts and bool(pure.parts), f"压缩包包含不安全路径: {name!r}")
    target = (base / Path(*pure.parts)).resolve()
    try:
        target.relative_to(base.resolve())
    except ValueError:
        fail(f"压缩包路径越出解压目录: {name!r}")
    return target


def extract_archive(archive: Path, pkg_name: str) -> Path:
    unpack_root = UNPACK_ROOT
    unpack_root.mkdir(parents=True, exist_ok=True)
    target_root = unpack_root / pkg_name
    if target_root.exists():
        shutil.rmtree(target_root)
    names: List[str] = []
    if archive.name.endswith(".zip"):
        try:
            zf = zipfile.ZipFile(archive)
        except zipfile.BadZipFile as exc:
            fail(f"压缩包损坏: {archive.name}（{type(exc).__name__}）")
        with zf:
            bad = zf.testzip()
            check(bad is None, f"压缩包 CRC 校验失败: {archive.name}")
            for item in zf.infolist():
                names.append(item.filename)
                target = safe_target(unpack_root, item.filename)
                mode_type = (item.external_attr >> 16) & 0o170000
                if mode_type == 0o120000:
                    fail(f"压缩包不应包含符号链接: {item.filename}")
                perms = (item.external_attr >> 16) & 0o777
                if item.is_dir():
                    target.mkdir(parents=True, exist_ok=True)
                    os.chmod(target, perms or 0o755)
                    continue
                target.parent.mkdir(parents=True, exist_ok=True)
                with zf.open(item) as src, open(target, "wb") as dst:
                    shutil.copyfileobj(src, dst)
                os.chmod(target, perms or 0o644)
    else:
        try:
            tf = tarfile.open(archive, "r:gz")
        except tarfile.TarError as exc:
            fail(f"压缩包损坏: {archive.name}（{type(exc).__name__}）")
        with tf:
            for item in tf.getmembers():
                names.append(item.name)
                target = safe_target(unpack_root, item.name)
                if item.issym() or item.islnk():
                    fail(f"压缩包不应包含链接: {item.name}")
                if item.isdir():
                    target.mkdir(parents=True, exist_ok=True)
                    os.chmod(target, item.mode & 0o777 or 0o755)
                    continue
                check(item.isfile(), f"压缩包包含不支持的条目类型: {item.name}")
                target.parent.mkdir(parents=True, exist_ok=True)
                source = tf.extractfile(item)
                check(source is not None, f"无法读取压缩包条目: {item.name}")
                with source, open(target, "wb") as dst:
                    shutil.copyfileobj(source, dst)
                os.chmod(target, item.mode & 0o777)
    tops = {PurePosixPath(name).parts[0] for name in names if PurePosixPath(name).parts}
    check(tops == {pkg_name}, f"压缩包顶层结构异常: {sorted(tops)}")
    check(target_root.is_dir(), "压缩包缺少顶层目录")
    return target_root


def check_binary_format(path: Path, os_name: str, arch: str) -> None:
    data = path.read_bytes()
    check(len(data) > 1024 * 1024, "二进制大小异常（过小）")
    if os_name == "linux":
        check(data[:4] == b"\x7fELF", "Linux 二进制不是 ELF 格式")
        check(data[4] == 2 and data[5] == 1, "Linux 二进制不是 64 位小端 ELF")
        machine = int.from_bytes(data[18:20], "little")
        want = {"amd64": 0x3E, "arm64": 0xB7}[arch]
        check(machine == want, f"Linux 二进制架构不匹配（期望 {arch}）")
    else:
        check(data[:2] == b"MZ", "Windows 二进制不是 PE 格式")
        e_lfanew = int.from_bytes(data[0x3C:0x40], "little")
        check(e_lfanew > 0 and e_lfanew + 6 <= len(data), "Windows 二进制 PE 头偏移非法")
        check(data[e_lfanew : e_lfanew + 4] == b"PE\x00\x00", "Windows 二进制缺少 PE 签名")
        machine = int.from_bytes(data[e_lfanew + 4 : e_lfanew + 6], "little")
        want = {"amd64": 0x8664, "arm64": 0xAA64}[arch]
        check(machine == want, f"Windows 二进制架构不匹配（期望 {arch}）")


def validate_examples(unpacked: Path) -> None:
    stdio_text = (unpacked / "examples/stdio.env.example").read_text(encoding="utf-8")
    for key in ("FEEDSTOCK_CENTER_URL", "FEEDSTOCK_MCP_CA_FILE", "FEEDSTOCK_MCP_DOWNLOAD_DIR", "FEEDSTOCK_MCP_PAT_FILE"):
        check(any(line.startswith(key + "=") for line in stdio_text.splitlines()), f"stdio 示例缺少 {key}")
    http_text = (unpacked / "examples/http.env.example").read_text(encoding="utf-8")
    for key in (
        "FEEDSTOCK_MCP_TRANSPORT",
        "FEEDSTOCK_CENTER_URL",
        "FEEDSTOCK_MCP_CA_FILE",
        "FEEDSTOCK_MCP_DOWNLOAD_DIR",
        "FEEDSTOCK_MCP_LISTEN",
    ):
        check(any(line.startswith(key + "=") for line in http_text.splitlines()), f"http 示例缺少 {key}")
    client_doc = load_json(unpacked / "examples/mcp-client.example.json")
    servers = client_doc.get("mcpServers", {})
    check("feedstock_mcp" in servers, "客户端示例服务 key 应为 feedstock_mcp")
    args = servers.get("feedstock_mcp", {}).get("args", [])
    for flag in ("--center-url", "--ca-file", "--download-dir", "--pat-file"):
        check(flag in args, f"客户端示例缺少 {flag}")
    check("--transport" not in args, "客户端示例不应强制指定 HTTP 传输")


def validate_package(unpacked: Path, pkg_name: str, os_name: str, arch: str, expected: Dict[str, Any]) -> None:
    bin_name = BINARY_NAME[os_name]
    expected_files = sorted([bin_name] + EXPECTED_FILES_COMMON + ["BUILD-INFO.json"])
    actual_files: List[str] = []
    for path in sorted(unpacked.rglob("*"), key=lambda p: p.relative_to(unpacked).as_posix()):
        check(not path.is_symlink(), f"包内不应包含符号链接: {path.relative_to(unpacked).as_posix()}")
        rel_file = path.relative_to(unpacked).as_posix()
        if path.is_dir():
            check(rel_file == "examples", f"包内存在非预期目录: {rel_file}")
            continue
        actual_files.append(rel_file)
    check(actual_files == expected_files, f"包内文件清单与预期不一致: {actual_files}")
    check(stat.S_IMODE((unpacked / bin_name).stat().st_mode) == 0o755, "二进制缺少可执行权限")
    for rel_file in expected_files:
        if rel_file == bin_name:
            continue
        check(stat.S_IMODE((unpacked / rel_file).stat().st_mode) == 0o644, f"文件权限应为 0644: {rel_file}")

    check_binary_format(unpacked / bin_name, os_name, arch)

    build_info = load_json(unpacked / "BUILD-INFO.json")
    check(isinstance(build_info, dict), "BUILD-INFO 顶层不是对象")
    check(set(build_info.keys()) == EXPECTED_BUILD_INFO_KEYS, "BUILD-INFO 字段集合异常")
    expected_meta = {
        "schema_version": "1",
        "package": PACKAGE,
        "version": VERSION,
        "commit": COMMIT,
        "source_dirty": SOURCE_DIRTY,
        "built_at": BUILT_AT,
        "platform": os_name,
        "arch": arch,
        "go_version": GO_VERSION,
        "protocol_versions": expected["protocol_versions"],
        "default_protocol_version": expected["default_protocol_version"],
        "entry": "./src/cmd/feedstock-mcp",
    }
    for key, value in expected_meta.items():
        check(build_info.get(key) == value, f"BUILD-INFO.{key} 与构建信息不一致")
    check(build_info.get("build") == {"cgo_enabled": False, "trimpath": True, "ldflags": "-s -w"}, "BUILD-INFO.build 异常")
    bin_bytes = (unpacked / bin_name).read_bytes()
    bin_entry = {"path": bin_name, "size_bytes": len(bin_bytes), "sha256": sha256_hex(bin_bytes)}
    check(build_info.get("binary") == bin_entry, "BUILD-INFO.binary 哈希/大小与实际不一致")

    file_entries = build_info.get("files")
    check(isinstance(file_entries, list), "BUILD-INFO.files 不是数组")
    actual_non_bin = sorted(rel_file for rel_file in expected_files if rel_file not in (bin_name, "BUILD-INFO.json"))
    listed: Dict[str, Dict[str, Any]] = {}
    for entry in file_entries:
        check(isinstance(entry, dict), "BUILD-INFO.files 条目格式异常")
        path_value = entry.get("path")
        check(isinstance(path_value, str) and path_value not in listed, "BUILD-INFO.files 路径缺失或重复")
        listed[path_value] = entry
    check(sorted(listed) == actual_non_bin, "BUILD-INFO.files 清单与实际文件不一致")
    for rel_file in actual_non_bin:
        data = (unpacked / rel_file).read_bytes()
        check(
            listed[rel_file].get("size_bytes") == len(data) and listed[rel_file].get("sha256") == sha256_hex(data),
            f"BUILD-INFO 中 {rel_file} 的哈希/大小与实际不一致",
        )

    readme = (unpacked / "README.md").read_text(encoding="utf-8")
    required_terms = EXPECTED_README_FLAGS + [
        "FEEDSTOCK_MCP_PAT_FILE",
        "FEEDSTOCK_MCP_PAT",
        "2025-11-25",
        "2025-06-18",
        "2026-07-28",
        "POST /mcp",
        "0700",
        "0600",
        "退出码",
        "BUILD-INFO.json",
        "stdio",
        "Streamable HTTP",
    ]
    missing = [term for term in required_terms if term not in readme]
    check(not missing, f"README 缺少必要内容: {missing}")
    check("../../" not in readme, "README 仍包含仓库相对链接")
    check_markdown_links_resolve(unpacked, readme, "README.md")
    validate_examples(unpacked)

    for rel_file in expected_files:
        if rel_file == bin_name:
            continue
        scan_text_for_secrets(unpacked / rel_file, rel_file)
    scan_binary_for_leaks(unpacked / bin_name, bin_name)
    info(f"{pkg_name}: 结构/哈希/格式/README/示例/秘密扫描通过")


# ---------------------------------------------------------------------------
# 主机可运行目标的 CLI 与离线协议检查
# ---------------------------------------------------------------------------
def clean_env() -> Dict[str, str]:
    return {key: value for key, value in os.environ.items() if not key.startswith("FEEDSTOCK_")}


def run_binary(
    binary: Path,
    args: List[str],
    *,
    input_text: Optional[str] = None,
    cwd: Optional[Path] = None,
    timeout: int = 60,
) -> subprocess.CompletedProcess:
    return subprocess.run(
        [str(binary)] + args,
        input=input_text,
        text=True,
        capture_output=True,
        timeout=timeout,
        env=clean_env(),
        cwd=str(cwd) if cwd else None,
    )


def run_cli_checks(unpacked: Path, pkg_name: str, expected: Dict[str, Any]) -> Dict[str, str]:
    binary = unpacked / "feedstock-mcp"
    work = SMOKE_ROOT / "cli" / pkg_name
    if work.exists():
        shutil.rmtree(work)
    work.mkdir(parents=True, exist_ok=True)
    dl = work / "downloads"
    dl.mkdir(mode=0o700)
    os.chmod(dl, 0o700)
    pat_file = work / "pat"
    pat_file.write_text("smoke-cli-pat-" + secrets.token_hex(12) + "\n", encoding="utf-8")
    os.chmod(pat_file, 0o600)

    # 1) --version
    result = run_binary(binary, ["--version"], cwd=work, timeout=20)
    check(result.returncode == 0, "--version 退出码非 0")
    check(result.stdout == f"{PACKAGE} {VERSION}\n", "--version 输出与包版本不一致")
    check(result.stderr == "", "--version 不应写 stderr")

    # 2) --help
    result = run_binary(binary, ["--help"], cwd=work, timeout=20)
    check(result.returncode == 0, "--help 退出码非 0")
    check(result.stderr == "", "--help 不应写 stderr")
    help_terms = EXPECTED_README_FLAGS + [
        "FEEDSTOCK_MCP_PAT",
        "FEEDSTOCK_CENTER_URL",
        "Exit codes",
    ]
    missing = [term for term in help_terms if term not in result.stdout]
    check(not missing, f"--help 缺少必要参数说明: {missing}")
    check("non-loopback" in result.stdout.lower(), "--help 缺少非回环监听约束说明")
    check(str(ROOT) not in result.stdout, "--help 包含本机仓库路径")

    # 3) 缺必填配置 → 退出码 2，stdout 干净。
    result = run_binary(binary, [], cwd=work, timeout=20)
    check(result.returncode == 2, "缺少必填配置时应退出 2")
    check(result.stdout == "", "配置错误时 stdout 应为空")
    check("center-url" in result.stderr, "配置错误说明缺少缺失项提示")

    # 4) 非回环 HTTP 监听无 TLS → 退出码 2。
    result = run_binary(
        binary,
        [
            "--transport",
            "http",
            "--listen",
            "0.0.0.0:8765",
            "--center-url",
            "https://127.0.0.1:1",
            "--download-dir",
            str(dl),
        ],
        cwd=work,
        timeout=20,
    )
    check(result.returncode == 2, "非回环监听缺少 TLS 时应退出 2")
    check(result.stdout == "", "非回环 TLS 校验失败时 stdout 应为空")
    check("non-loopback" in result.stderr.lower(), "非回环 TLS 校验错误说明异常")

    # 5) 离线 stdio initialize → tools/list → ping，不依赖中心。
    init = {
        "jsonrpc": "2.0",
        "id": 1,
        "method": "initialize",
        "params": {
            "protocolVersion": "2025-11-25",
            "capabilities": {},
            "clientInfo": {"name": "package-smoke", "version": "1.0.0"},
        },
    }
    lines = [
        json.dumps(init, ensure_ascii=False),
        json.dumps({"jsonrpc": "2.0", "method": "notifications/initialized"}, ensure_ascii=False),
        json.dumps({"jsonrpc": "2.0", "id": 2, "method": "tools/list"}, ensure_ascii=False),
        json.dumps({"jsonrpc": "2.0", "id": 3, "method": "ping"}, ensure_ascii=False),
    ]
    result = run_binary(
        binary,
        [
            "--center-url",
            "https://localhost:8443",
            "--download-dir",
            str(dl),
            "--pat-file",
            str(pat_file),
        ],
        input_text="\n".join(lines) + "\n",
        cwd=work,
        timeout=30,
    )
    check(result.returncode == 0, "离线 stdio initialize/tools/list 退出码非 0")
    check(str(pat_file) not in result.stdout and str(ROOT) not in result.stdout, "离线 stdio stdout 包含本机路径")
    raw_lines = [line for line in result.stdout.splitlines() if line.strip()]
    check(len(raw_lines) == 3, f"离线 stdio 响应行数异常（期望 3 行，实际 {len(raw_lines)}）")
    try:
        messages = [json.loads(line) for line in raw_lines]
    except json.JSONDecodeError:
        fail("离线 stdio stdout 不是纯 JSON-RPC 行")
    check([msg.get("id") for msg in messages] == [1, 2, 3], "离线 stdio 响应 id 顺序异常")
    check(messages[0].get("result") == expected["initialize_result"], "initialize 结果与 spec/mcp/server.json 不一致")
    check(messages[1].get("result") == expected["tools"], "tools/list 结果与 spec/mcp/tools.json 不一致")
    check(messages[2].get("result") == {}, "ping 结果应为空对象")
    check(not any(dl.iterdir()), "离线初始化后下载目录不应出现文件")

    shutil.rmtree(work)
    return {
        "cli_version": f"{PACKAGE} {VERSION}",
        "cli_help": "ok",
        "config_errors": "ok",
        "stdio_initialize_tools_list": "ok",
    }


# ---------------------------------------------------------------------------
# fake TLS 中心/连接器四工具冒烟
# ---------------------------------------------------------------------------
class SmokeHTTPServer(http.server.ThreadingHTTPServer):
    daemon_threads = True
    allow_reuse_address = True


def run_fake_center_smoke(unpacked: Path, expected: Dict[str, Any]) -> Dict[str, Any]:
    binary = unpacked / "feedstock-mcp"
    if shutil.which("openssl") is None:
        fail("缺少 openssl，无法生成 fake 中心冒烟用证书；可安装 openssl 或使用 --skip-smoke")
    smoke_root = SMOKE_ROOT / "fake-center"
    if smoke_root.exists():
        shutil.rmtree(smoke_root)
    tls_dir = smoke_root / "tls"
    tls_dir.mkdir(parents=True)
    cert = tls_dir / "cert.pem"
    key = tls_dir / "key.pem"
    openssl_cmd = [
        "openssl",
        "req",
        "-x509",
        "-newkey",
        "rsa:2048",
        "-nodes",
        "-keyout",
        str(key),
        "-out",
        str(cert),
        "-days",
        "2",
        "-subj",
        "/CN=feedstock-mcp-smoke",
        "-addext",
        "subjectAltName=IP:127.0.0.1,DNS:localhost",
        "-addext",
        "basicConstraints=critical,CA:TRUE",
        "-addext",
        "keyUsage=critical,digitalSignature,keyEncipherment,keyCertSign",
        "-addext",
        "extendedKeyUsage=serverAuth",
    ]
    try:
        openssl_result = subprocess.run(openssl_cmd, capture_output=True, text=True, timeout=60)
    except subprocess.TimeoutExpired:
        fail("生成临时自签证书超时（openssl）")
    check(openssl_result.returncode == 0, "生成临时自签证书失败（openssl）")
    os.chmod(key, 0o600)

    downloads = smoke_root / "downloads"
    downloads.mkdir(mode=0o700)
    os.chmod(downloads, 0o700)
    pat = "smoke-pat-" + secrets.token_hex(16)
    ticket = "smoke-ticket-" + secrets.token_hex(16)
    content = b"feedstock-mcp package smoke fixture\n"
    content_sha = sha256_hex(content)
    pat_file = smoke_root / "pat"
    pat_file.write_text(pat + "\n", encoding="utf-8")
    os.chmod(pat_file, 0o600)

    now = datetime.now(timezone.utc)
    ticket_expires = (now + timedelta(minutes=5)).strftime("%Y-%m-%dT%H:%M:%SZ")
    created_at = now.strftime("%Y-%m-%dT%H:%M:%SZ")
    expires_at = (now + timedelta(days=7)).strftime("%Y-%m-%dT%H:%M:%SZ")

    search_page = {
        "schema_version": "1",
        "items": [
            {
                "project_id": SMOKE_PROJECT_ID,
                "connector_id": SMOKE_CONNECTOR_ID,
                "connector_online": True,
                "project_name": "2026 年度经营分析",
                "project_summary": "年度经营分析相关的报告、明细与会议材料。",
                "tags": ["年度报告", "财务"],
                "project_max_classification": "L2",
                "owner": {"user_id": SMOKE_OWNER_ID, "display_name": "数据所有者"},
                "updated_at": "2026-12-18T08:30:00Z",
                "matched_files": [
                    {
                        "file_id": SMOKE_FILE_ID,
                        "path": "reports/smoke-report.txt",
                        "summary": "打包冒烟用合成文件（不含真实数据）。",
                        "content_hash": content_sha,
                        "classification": "L2",
                        "discoverability": "public",
                        "snippet": "合成冒烟片段。",
                        "access_status": "granted",
                        "updated_at": "2026-12-18T08:25:00Z",
                        "matched_by": "both",
                    }
                ],
                "access_summary": "partial",
            }
        ],
        "page": 1,
        "page_size": 5,
        "total": 1,
    }
    project_detail = {
        "project_id": SMOKE_PROJECT_ID,
        "connector_id": SMOKE_CONNECTOR_ID,
        "project_name": "2026 年度经营分析",
        "project_summary": "年度经营分析相关的报告、明细与会议材料。",
        "tags": ["年度报告", "财务"],
        "project_max_classification": "L2",
        "owner": {"user_id": SMOKE_OWNER_ID, "display_name": "数据所有者"},
        "discoverability": "public",
        "updated_at": "2026-12-18T08:30:00Z",
        "connector_online": True,
        "files": [
            {
                "file_id": SMOKE_FILE_ID,
                "path": "reports/smoke-report.txt",
                "summary": "打包冒烟用合成文件（不含真实数据）。",
                "content_hash": content_sha,
                "classification": "L2",
                "discoverability": "public",
                "access_status": "granted",
                "updated_at": "2026-12-18T08:25:00Z",
            }
        ],
    }
    grant_doc = {
        "grant_id": SMOKE_GRANT_ID,
        "resources": [{"type": "file", "id": SMOKE_FILE_ID}],
        "subject": {"type": "user", "id": SMOKE_USER_ID},
        "action": "fetch_raw",
        "state": "pending",
        "purpose": "用于年度经营分析。",
        "created_at": created_at,
        "expires_at": expires_at,
    }
    auth_user = {
        "user_id": SMOKE_USER_ID,
        "username": "smoke-user",
        "display_name": "冒烟用户",
        "enabled": True,
        "is_admin": False,
        "created_at": "2026-12-18T00:00:00Z",
    }
    state: Dict[str, Any] = {
        "pat": pat,
        "ticket": ticket,
        "content": content,
        "content_sha": content_sha,
        "center_requests": [],
        "connector_requests": [],
        "connector_port": 0,
    }

    class BaseHandler(http.server.BaseHTTPRequestHandler):
        protocol_version = "HTTP/1.1"
        server_version = "feedstock-mcp-smoke"
        sys_version = ""

        def log_message(self, format: str, *args: Any) -> None:  # noqa: A002
            return

        def request_id(self) -> str:
            raw = (self.headers.get("X-Request-Id") or "").strip()
            return raw if re.fullmatch(r"[A-Za-z0-9_.-]{1,128}", raw) else str(uuid.uuid4())

        def read_body(self) -> bytes:
            try:
                length = int(self.headers.get("Content-Length") or "0")
            except ValueError:
                length = 0
            return self.rfile.read(length) if length > 0 else b""

        def send_payload(self, status: int, body: bytes, content_type: str, rid: str, extra: Optional[Dict[str, str]] = None) -> None:
            self.send_response(status)
            self.send_header("Content-Type", content_type)
            self.send_header("Content-Length", str(len(body)))
            self.send_header("X-Request-Id", rid)
            self.send_header("Cache-Control", "no-store")
            for key_name, value in (extra or {}).items():
                self.send_header(key_name, value)
            self.end_headers()
            if body:
                self.wfile.write(body)

        def send_json(self, status: int, obj: Any, rid: str) -> None:
            body = json.dumps(obj, ensure_ascii=False).encode("utf-8")
            self.send_payload(status, body, "application/json", rid)

        def send_problem(self, status: int, code: str, detail: str, rid: str) -> None:
            obj = {
                "type": f"urn:feedstock:error:{code}",
                "title": code,
                "status": status,
                "detail": detail,
                "code": code,
                "request_id": rid,
            }
            body = json.dumps(obj, ensure_ascii=False).encode("utf-8")
            self.send_payload(status, body, "application/problem+json", rid)

    class CenterHandler(BaseHandler):
        def do_POST(self) -> None:  # noqa: N802
            parsed = urllib.parse.urlsplit(self.path)
            query = urllib.parse.parse_qs(parsed.query, keep_blank_values=True)
            body = self.read_body()
            rid = self.request_id()
            auth = self.headers.get("Authorization", "")
            state["center_requests"].append(
                {
                    "path": parsed.path,
                    "query": query,
                    "auth_ok": auth == "Bearer " + pat,
                    "has_pat": pat in auth,
                    "has_ticket": ticket in auth,
                    "rid": rid,
                    "body": body,
                }
            )
            if auth != "Bearer " + pat:
                if not auth.strip():
                    self.send_problem(401, "auth.login_required", "A valid access token is required.", rid)
                else:
                    self.send_problem(401, "auth.token_invalid", "The access token is invalid.", rid)
                return
            if parsed.path == "/api/v1/auth/me":
                self.send_json(200, auth_user, rid)
                return
            if parsed.path == "/api/v1/search":
                self.send_json(200, search_page, rid)
                return
            if parsed.path == "/api/v1/projects/detail":
                if query.get("project_id", [""])[0] != SMOKE_PROJECT_ID:
                    self.send_problem(404, "resource.not_found", "The resource does not exist or is not visible to the caller.", rid)
                    return
                self.send_json(200, project_detail, rid)
                return
            if parsed.path == "/api/v1/grants/create":
                try:
                    grant_req = json.loads(body.decode("utf-8"))
                except Exception:
                    self.send_problem(400, "validation.failed", "The request body is invalid.", rid)
                    return
                valid = (
                    isinstance(grant_req, dict)
                    and grant_req.get("action") == "fetch_raw"
                    and grant_req.get("subject") == {"type": "user", "id": SMOKE_USER_ID}
                    and grant_req.get("resources") == [{"type": "file", "id": SMOKE_FILE_ID}]
                    and isinstance(grant_req.get("purpose"), str)
                    and bool(grant_req["purpose"].strip())
                )
                if not valid:
                    self.send_problem(422, "validation.failed", "The access request is not valid.", rid)
                    return
                self.send_json(201, grant_doc, rid)
                return
            if parsed.path == "/api/v1/files/fetch-ticket":
                if query.get("file_id", [""])[0] != SMOKE_FILE_ID:
                    self.send_problem(404, "resource.not_found", "The resource does not exist or is not visible to the caller.", rid)
                    return
                self.send_json(
                    200,
                    {
                        "schema_version": "1",
                        "ticket": ticket,
                        "connector_url": f"https://127.0.0.1:{state['connector_port']}/v1/files/content",
                        "expires_at": ticket_expires,
                        "file_id": SMOKE_FILE_ID,
                        "file_hash": content_sha,
                    },
                    rid,
                )
                return
            self.send_problem(404, "resource.not_found", "The resource does not exist or is not visible to the caller.", rid)

    class ConnectorHandler(BaseHandler):
        def do_POST(self) -> None:  # noqa: N802
            parsed = urllib.parse.urlsplit(self.path)
            query = urllib.parse.parse_qs(parsed.query, keep_blank_values=True)
            self.read_body()
            rid = self.request_id()
            auth = self.headers.get("Authorization", "")
            state["connector_requests"].append(
                {
                    "path": parsed.path,
                    "query": query,
                    "auth_equals_ticket": auth == "Bearer " + ticket,
                    "auth_equals_pat": auth == "Bearer " + pat,
                    "accept_encoding": self.headers.get("Accept-Encoding", ""),
                    "rid": rid,
                }
            )
            if parsed.path != "/v1/files/content":
                self.send_problem(404, "resource.not_found", "The resource does not exist.", rid)
                return
            if auth != "Bearer " + ticket:
                self.send_problem(401, "ticket.invalid", "The ticket is invalid.", rid)
                return
            if query.get("file_id", [""])[0] != SMOKE_FILE_ID:
                self.send_problem(404, "resource.not_found", "The resource does not exist.", rid)
                return
            self.send_payload(
                200,
                content,
                "application/octet-stream",
                rid,
                extra={
                    "Content-Disposition": "attachment; filename*=UTF-8''smoke-report.txt",
                    "X-Feedstock-Content-Hash": content_sha,
                },
            )

    connector_server = SmokeHTTPServer(("127.0.0.1", 0), ConnectorHandler)
    connector_port = int(connector_server.server_address[1])
    center_server = SmokeHTTPServer(("127.0.0.1", 0), CenterHandler)
    center_port = int(center_server.server_address[1])
    state["connector_port"] = connector_port

    tls_ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    tls_ctx.minimum_version = ssl.TLSVersion.TLSv1_2
    try:
        tls_ctx.load_cert_chain(certfile=str(cert), keyfile=str(key))
    except Exception:
        connector_server.server_close()
        center_server.server_close()
        fail("加载临时自签证书失败")
    for server in (connector_server, center_server):
        server.socket = tls_ctx.wrap_socket(server.socket, server_side=True)
    threads = [
        threading.Thread(target=server.serve_forever, kwargs={"poll_interval": 0.05}, daemon=True)
        for server in (connector_server, center_server)
    ]
    for thread in threads:
        thread.start()

    init = {
        "jsonrpc": "2.0",
        "id": 1,
        "method": "initialize",
        "params": {
            "protocolVersion": "2025-11-25",
            "capabilities": {},
            "clientInfo": {"name": "package-smoke", "version": "1.0.0"},
        },
    }
    calls = [
        (
            2,
            "feedstock_search_projects",
            {"q": "年度 经营 报告", "search_mode": "hybrid", "tags": ["年度报告"], "access_status": "granted", "top_k": 5, "page": 1},
        ),
        (3, "feedstock_get_project", {"project_id": SMOKE_PROJECT_ID}),
        (
            4,
            "feedstock_request_access",
            {
                "resource_type": "file",
                "resource_id": SMOKE_FILE_ID,
                "action": "fetch_raw",
                "purpose": "用于年度经营分析。",
                "expires_in_days": 30,
            },
        ),
        (5, "feedstock_download_file", {"project_id": SMOKE_PROJECT_ID, "file_id": SMOKE_FILE_ID}),
    ]
    lines = [
        json.dumps(init, ensure_ascii=False),
        json.dumps({"jsonrpc": "2.0", "method": "notifications/initialized"}, ensure_ascii=False),
    ]
    for call_id, name, arguments in calls:
        lines.append(
            json.dumps(
                {"jsonrpc": "2.0", "id": call_id, "method": "tools/call", "params": {"name": name, "arguments": arguments}},
                ensure_ascii=False,
            )
        )

    binary_args = [
        "--center-url",
        f"https://127.0.0.1:{center_port}",
        "--ca-file",
        str(cert),
        "--download-dir",
        str(downloads),
        "--pat-file",
        str(pat_file),
    ]
    proc: Optional[subprocess.CompletedProcess] = None
    try:
        try:
            proc = subprocess.run(
                [str(binary)] + binary_args,
                input="\n".join(lines) + "\n",
                text=True,
                capture_output=True,
                timeout=90,
                env=clean_env(),
                cwd=str(smoke_root),
            )
        except subprocess.TimeoutExpired:
            fail("fake 中心冒烟超时（90s）")
    finally:
        for server in (connector_server, center_server):
            try:
                server.shutdown()
            except Exception:
                pass
            try:
                server.server_close()
            except Exception:
                pass

    assert proc is not None
    # 仅保留在临时 smoke 目录，供失败排查；成功时随目录删除，绝不进入包或摘要。
    (smoke_root / "mcp-stdout.log").write_text(proc.stdout, encoding="utf-8")
    (smoke_root / "mcp-stderr.log").write_text(proc.stderr, encoding="utf-8")
    check(proc.returncode == 0, f"fake 中心冒烟进程退出码异常（{proc.returncode}）")

    raw_lines = [line for line in proc.stdout.splitlines() if line.strip()]
    check(len(raw_lines) == 5, f"fake 中心冒烟响应行数异常（期望 5 行，实际 {len(raw_lines)}）")
    try:
        messages = [json.loads(line) for line in raw_lines]
    except json.JSONDecodeError:
        fail("fake 中心冒烟 stdout 不是纯 JSON-RPC 行")
    check([msg.get("id") for msg in messages] == [1, 2, 3, 4, 5], "fake 中心冒烟响应 id 顺序异常")
    check(messages[0].get("result") == expected["initialize_result"], "fake 中心冒烟 initialize 结果异常")

    def tool_result(msg: Dict[str, Any]) -> Tuple[Dict[str, Any], Dict[str, Any]]:
        result = msg.get("result")
        check(isinstance(result, dict), "工具响应缺少 result 对象")
        check(result.get("isError") is False, "工具调用返回 isError=true")
        content_blocks = result.get("content")
        check(isinstance(content_blocks, list) and len(content_blocks) == 1, "工具成功结果应恰有 1 个 content 块")
        check(content_blocks[0].get("type") == "text", "工具成功结果 content 类型应为 text")
        structured = result.get("structuredContent")
        check(isinstance(structured, dict), "工具成功结果缺少 structuredContent")
        check(structured.get("schema_version") == "1", "工具结果 schema_version 应为 1")
        rid = structured.get("request_id")
        check(isinstance(rid, str) and bool(re.fullmatch(r"[A-Za-z0-9_.-]{1,128}", rid)), "工具结果 request_id 非法")
        try:
            check(json.loads(content_blocks[0]["text"]) == structured, "content[0].text 与 structuredContent 不一致")
        except json.JSONDecodeError:
            fail("content[0].text 不是合法 JSON")
        return result, structured

    _, search_out = tool_result(messages[1])
    check([item.get("project_id") for item in search_out.get("items", [])] == [SMOKE_PROJECT_ID], "search 结果项目异常")
    matched = search_out["items"][0].get("matched_files", [])
    check([f.get("file_id") for f in matched] == [SMOKE_FILE_ID], "search 结果 matched_files 异常")
    check(matched[0].get("access_status") == "granted", "search 结果 access_status 异常")

    _, project_out = tool_result(messages[2])
    check([f.get("file_id") for f in project_out.get("files", [])] == [SMOKE_FILE_ID], "get_project 结果文件异常")
    check(project_out["files"][0].get("access_status") == "granted", "get_project 结果 access_status 异常")

    _, grant_out = tool_result(messages[3])
    check(grant_out.get("state") == "pending", "request_access 结果 state 应为 pending")
    check(grant_out.get("grant_id") == SMOKE_GRANT_ID, "request_access 结果 grant_id 异常")
    check(grant_out.get("action") == "fetch_raw", "request_access 结果 action 异常")
    check(grant_out.get("subject") == {"type": "user", "id": SMOKE_USER_ID}, "request_access 结果 subject 异常")
    check(grant_out.get("resources") == [{"type": "file", "id": SMOKE_FILE_ID}], "request_access 结果 resources 异常")

    _, download_out = tool_result(messages[4])
    check(download_out.get("file_id") == SMOKE_FILE_ID, "download 结果 file_id 异常")
    check(download_out.get("project_id") == SMOKE_PROJECT_ID, "download 结果 project_id 异常")
    check(download_out.get("content_hash") == content_sha, "download 结果 content_hash 异常")
    check(download_out.get("bytes") == len(content), "download 结果 bytes 异常")
    check(download_out.get("filename") == "smoke-report.txt", "download 结果 filename 异常")
    check(download_out.get("path") == "reports/smoke-report.txt", "download 结果 path 异常")
    check(download_out.get("classification") == "L2", "download 结果 classification 异常")
    check(download_out.get("access_status") == "granted", "download 结果 access_status 异常")
    saved_raw = download_out.get("saved_path")
    check(isinstance(saved_raw, str) and os.path.isabs(saved_raw), "download 结果 saved_path 应为绝对路径")
    saved_path = Path(saved_raw)
    check(saved_path.exists() and saved_path.is_file(), "下载文件未落盘")
    check(saved_path.parent.resolve() == downloads.resolve(), "下载文件不在下载目录内")
    check(saved_path.name == "smoke-report.txt", "下载文件名异常")
    saved_data = saved_path.read_bytes()
    check(saved_data == content and sha256_hex(saved_data) == content_sha, "下载文件内容/hash 与预期不一致")
    check(stat.S_IMODE(saved_path.stat().st_mode) == 0o600, "下载文件权限应为 0600")
    check(stat.S_IMODE(downloads.stat().st_mode) == 0o700, "下载目录权限应为 0700")
    check(sorted(p.name for p in downloads.iterdir()) == ["smoke-report.txt"], "下载目录存在临时文件或多余文件")

    center_reqs = state["center_requests"]
    conn_reqs = state["connector_requests"]
    check(bool(center_reqs), "fake 中心未收到请求")
    for req in center_reqs:
        check(req["auth_ok"] and req["has_pat"] and not req["has_ticket"], "中心请求携带了错误身份凭据")
    for req in conn_reqs:
        check(req["auth_equals_ticket"] and not req["auth_equals_pat"], "连接器请求携带了错误身份凭据")
        check("identity" in req["accept_encoding"].lower(), "连接器请求 Accept-Encoding 异常")
    paths = Counter(req["path"] for req in center_reqs)
    check(
        paths
        == Counter(
            {
                "/api/v1/search": 1,
                "/api/v1/projects/detail": 2,
                "/api/v1/auth/me": 1,
                "/api/v1/grants/create": 1,
                "/api/v1/files/fetch-ticket": 1,
            }
        ),
        "中心接口调用次数与预期不一致",
    )
    check(len(conn_reqs) == 1, "连接器下载请求次数应为 1")
    for req in center_reqs:
        if req["path"] == "/api/v1/projects/detail":
            check(req["query"].get("project_id") == [SMOKE_PROJECT_ID], "项目详情 project_id 参数异常")
        elif req["path"] == "/api/v1/files/fetch-ticket":
            check(req["query"].get("file_id") == [SMOKE_FILE_ID], "取票 file_id 参数异常")
        elif req["path"] == "/api/v1/search":
            check(req["query"].get("top_k") == ["5"], "检索 top_k 参数异常")
    check(conn_reqs[0]["query"].get("file_id") == [SMOKE_FILE_ID], "连接器 file_id 参数异常")
    all_rids = {req["rid"] for req in center_reqs} | {req["rid"] for req in conn_reqs}
    for msg in messages[1:]:
        rid = msg["result"]["structuredContent"]["request_id"]
        check(rid in all_rids, "工具 request_id 未透传到中心/连接器请求")

    # 工具结果中的 saved_path 是真实落盘路径；只要求日志不含本机路径，输出不含秘密/原文。
    for label, value in (("PAT", pat), ("ticket", ticket), ("原文标记", content.decode("utf-8").strip())):
        check(value not in proc.stdout, f"工具输出疑似包含{label}")
        check(value not in proc.stderr, f"MCP 日志疑似包含{label}")
    check(str(ROOT) not in proc.stderr, "MCP 日志包含本机仓库路径")
    check("/home/" not in proc.stderr, "MCP 日志包含用户主目录")

    (OUT_DIR / "smoke-mcp.log").write_text(proc.stderr, encoding="utf-8")
    os.chmod(OUT_DIR / "smoke-mcp.log", 0o600)
    shutil.rmtree(smoke_root)
    return {
        "tools": ["feedstock_search_projects", "feedstock_get_project", "feedstock_request_access", "feedstock_download_file"],
        "download_bytes": len(content),
        "download_sha256": content_sha,
        "request_id_correlation": "ok",
        "secret_scan": "ok",
    }


# ---------------------------------------------------------------------------
# 主流程
# ---------------------------------------------------------------------------
def write_package_info(results: List[Dict[str, Any]], smoke_info: Dict[str, Any]) -> None:
    lines: List[str] = [
        f"package: {PACKAGE}",
        f"version: {VERSION}",
        f"commit: {COMMIT}",
        f"source_dirty: {str(SOURCE_DIRTY).lower()}",
        f"built_at: {BUILT_AT}",
        f"go_version: {GO_VERSION}",
        f"targets: {', '.join(f'{os_name}/{arch}' for os_name, arch in TARGETS)}",
    ]
    for item in results:
        lines.append("")
        lines.append(f"[{item['platform']}/{item['arch']}]")
        lines.append(f"archive: {item['archive']}")
        lines.append(f"size_bytes: {item['size_bytes']}")
        lines.append(f"sha256: {item['sha256']}")
        lines.append(f"binary: {item['binary']}")
        lines.append(f"binary_sha256: {item['binary_sha256']}")
        lines.append(f"files: {item['file_count']}")
        for key in (
            "structure",
            "hashes",
            "cli_help",
            "cli_version",
            "config_errors",
            "stdio_initialize_tools_list",
            "runtime",
            "smoke",
        ):
            if key in item:
                lines.append(f"{key}: {item[key]}")
    lines.append("")
    lines.append("[smoke]")
    if smoke_info:
        lines.append("status: ok")
        lines.append(f"tools: {','.join(smoke_info['tools'])}")
        lines.append(f"download_bytes: {smoke_info['download_bytes']}")
        lines.append(f"download_sha256: {smoke_info['download_sha256']}")
        lines.append(f"request_id_correlation: {smoke_info['request_id_correlation']}")
        lines.append(f"secret_scan: {smoke_info['secret_scan']}")
        lines.append(f"log: {rel_path(OUT_DIR / 'smoke-mcp.log')}")
    else:
        lines.append("status: skipped")
    (OUT_DIR / "package-info.txt").write_text("\n".join(lines) + "\n", encoding="utf-8")


def main() -> int:
    check(bool(TARGETS), "--targets 为空")
    for target in TARGETS:
        check(target in ALLOWED_TARGETS, f"不支持的 --targets 目标: {'/'.join(target)}")
    check(len(set(TARGETS)) == len(TARGETS), "--targets 存在重复目标")
    expected = load_expected()

    host_os = "linux" if sys.platform.startswith("linux") else ("windows" if sys.platform.startswith("win") else "other")
    machine = platform.machine().lower()
    host_arch = {"x86_64": "amd64", "amd64": "amd64", "aarch64": "arm64", "arm64": "arm64"}.get(machine, machine)

    results: List[Dict[str, Any]] = []
    unpacked_cache: Dict[Tuple[str, str], Path] = {}
    for os_name, arch in TARGETS:
        pkg_name = f"{PACKAGE}-{VERSION}-{os_name}-{arch}"
        bin_name = BINARY_NAME[os_name]
        heading(f"{os_name}/{arch}")
        stage = BUILD_STAGE_ROOT / pkg_name
        check(stage.is_dir(), f"缺少构建 stage: {pkg_name}")
        stage_common(stage, os_name, arch, expected)
        archive = create_archive(stage, pkg_name, os_name, bin_name)
        unpacked = extract_archive(archive, pkg_name)
        unpacked_cache[(os_name, arch)] = unpacked
        validate_package(unpacked, pkg_name, os_name, arch, expected)

        archive_bytes = archive.read_bytes()
        bin_bytes = (unpacked / bin_name).read_bytes()
        item: Dict[str, Any] = {
            "platform": os_name,
            "arch": arch,
            "archive": rel_path(archive),
            "size_bytes": len(archive_bytes),
            "sha256": sha256_hex(archive_bytes),
            "binary": bin_name,
            "binary_sha256": sha256_hex(bin_bytes),
            "file_count": len(list(unpacked.rglob("*"))) - 1,
            "structure": "ok",
            "hashes": "ok",
        }
        runnable = os_name == "linux" and arch == host_arch
        if runnable:
            cli_info = run_cli_checks(unpacked, pkg_name, expected)
            item.update(cli_info)
            item["runtime"] = "ok"
        else:
            item["runtime"] = "skipped (platform mismatch)"
            item["cli_help"] = "skipped"
            item["stdio_initialize_tools_list"] = "skipped"
        results.append(item)
        ok(f"{pkg_name}: {item['size_bytes']} 字节 sha256={item['sha256']}")

    host_target = next(((os_name, arch) for os_name, arch in TARGETS if os_name == "linux" and arch == host_arch), None)
    smoke_info: Dict[str, Any] = {}
    if SKIP_SMOKE:
        info("已按 --skip-smoke 跳过 fake 中心四工具冒烟")
    elif host_target is None:
        print("  WARN 当前主机没有可运行的 Linux 目标（linux/%s），跳过 fake 中心四工具冒烟" % host_arch, file=sys.stderr)
    else:
        heading("fake 中心四工具冒烟")
        smoke_info = run_fake_center_smoke(unpacked_cache[host_target], expected)
        ok("fake 中心冒烟通过（search/get_project/request_access/download_file；哈希/权限/身份/敏感扫描）")
        for item in results:
            if (item["platform"], item["arch"]) == host_target:
                item["smoke"] = "ok"

    write_package_info(results, smoke_info)
    shutil.rmtree(OUT_DIR / ".stage", ignore_errors=True)
    shutil.rmtree(OUT_DIR / ".build", ignore_errors=True)
    shutil.rmtree(OUT_DIR / ".smoke", ignore_errors=True)

    heading("结果")
    for item in results:
        extra = f"runtime={item.get('runtime')}"
        if item.get("smoke"):
            extra += ", smoke=ok"
        print(f"  - {item['archive']}  {item['size_bytes']} 字节  sha256={item['sha256']}  [{extra}]")
    if smoke_info:
        print(
            f"  - fake 中心冒烟: {','.join(smoke_info['tools'])}；下载 {smoke_info['download_bytes']} 字节，"
            f"sha256={smoke_info['download_sha256']}"
        )
    ok(f"打包与验证完成；摘要见 {rel_path(OUT_DIR / 'package-info.txt')}")
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except PackageError as exc:
        print(f"[FAIL] {exc}", file=sys.stderr)
        sys.exit(1)
    except KeyboardInterrupt:
        print("[FAIL] 已中断", file=sys.stderr)
        sys.exit(130)
    except Exception as exc:  # noqa: BLE001 - 打包脚本需非零退出且不泄露秘密
        print(f"[FAIL] 未预期错误 {type(exc).__name__}", file=sys.stderr)
        sys.exit(1)
PY

case "$OUT_DIR" in
  "$ROOT"/*) DISPLAY_OUT="${OUT_DIR#$ROOT/}" ;;
  *) DISPLAY_OUT="$OUT_DIR" ;;
esac
echo "package-mcp: 完成；产物与验证摘要见 ${DISPLAY_OUT}/package-info.txt"
