#!/usr/bin/env bash
# 打包 feedstock 数据治理 agent skill，并验证解压后的包结构、frontmatter、相对链接、秘密与本机绝对路径。
#
# 用法：
#   bash scripts/package-skills.sh [--format auto|zip|tar.gz] [--ref <git-ref>] [--out-dir <目录>]
#
#   --format auto   默认。使用 Python zipfile 生成 .zip（固定 UTF-8 文件名与时间戳，不依赖本机 zip）。
#   --format zip    使用 Python zipfile 生成 .zip。
#   --format tar.gz 使用 Python tarfile 生成 .tar.gz。
#   --ref <ref>     从指定 git 提交快照打包（默认使用当前工作树）；按提交打包时使用。
#   --out-dir <目录> 输出目录（默认 tmp/skill-packages/）。
#
# 行为：
#   - 只打包 feedstock-data-governance 一个 SKILL 到 tmp/skill-packages/feedstock-data-governance-<release-version>.zip（或 .tar.gz）；
#     打包时复制 docs/data-governance.md 与 spec/schemas/ingest-request.json 作为规范/契约副本，仓库内不保留重复副本。
#   - 运行数据治理辅助脚本的固定用例（有效示例、无效请求、schema 形状、CLI-only 文档要求）。
#   - 包内 Markdown 链接在打包时改写：指向已复制副本的链接改写为包内相对路径；指向仓库其他
#     文档的链接改写为“仓库路径 `docs/...`”文字；解压后校验所有包内相对链接可解析。
#   - 校验 frontmatter（name/description、触发分支关键词、model-invoked）、SKILL.md 行数预算、
#     包结构与必需文件清单、无真实凭据形态、无本机绝对路径、无检索技能/连接器配置与运行时内容、
#     无安装目录与旧连接器命令；任一失败非零退出。
#   - 清理输出目录中旧的 feedstock skill 包产物与临时校验目录；成功后输出目录只保留本次归档。
#   - 产物在 tmp/skill-packages/（gitignore，不入库）；不联网、不需要凭据、不打印任何秘密。
#
# 前置条件：bash、Python 3.8+（仅标准库）；可选 zip（优先）或 tar；不调用真实中心。
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
OUT_DIR="$ROOT/tmp/skill-packages"
FORMAT="auto"
REF=""
SOURCE_ROOT=""

usage() {
  awk 'NR == 1 { next } /^#/ { sub(/^# ?/, ""); print; next } { exit }' "${BASH_SOURCE[0]}"
}

while [ $# -gt 0 ]; do
  case "$1" in
    --format)
      [ $# -ge 2 ] || { echo "package-skills: --format 需要参数" >&2; exit 2; }
      FORMAT="$2"
      shift 2
      ;;
    --format=*)
      FORMAT="${1#--format=}"
      shift
      ;;
    --ref)
      [ $# -ge 2 ] || { echo "package-skills: --ref 需要 git 引用" >&2; exit 2; }
      REF="$2"
      shift 2
      ;;
    --ref=*)
      REF="${1#--ref=}"
      shift
      ;;
    --out-dir)
      [ $# -ge 2 ] || { echo "package-skills: --out-dir 需要目录" >&2; exit 2; }
      OUT_DIR="$2"
      shift 2
      ;;
    --out-dir=*)
      OUT_DIR="${1#--out-dir=}"
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "package-skills: 未知参数: $1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

case "$FORMAT" in
  auto|zip|tar.gz) ;;
  *) echo "package-skills: --format 只支持 auto|zip|tar.gz" >&2; exit 2 ;;
esac

command -v python3 >/dev/null 2>&1 || { echo "package-skills: 需要 python3（3.8+）" >&2; exit 2; }
command -v git >/dev/null 2>&1 || { echo "package-skills: 需要 git 以生成发布版本" >&2; exit 2; }

TMP_SRC=""
cleanup() {
  if [ -n "${TMP_SRC:-}" ] && [ -d "$TMP_SRC" ]; then rm -rf "$TMP_SRC"; fi
  return 0
}
trap cleanup EXIT

if [ -n "$REF" ]; then
  command -v tar >/dev/null 2>&1 || { echo "package-skills: --ref 需要 tar" >&2; exit 2; }
  COMMIT="$(git -C "$ROOT" rev-parse --verify "${REF}^{commit}" 2>/dev/null || true)"
  [ -n "$COMMIT" ] || { echo "package-skills: 无法解析 git 引用: $REF" >&2; exit 2; }
  mkdir -p "$ROOT/tmp"
  TMP_SRC="$(mktemp -d "$ROOT/tmp/.skill-src.XXXXXX")"
  git -C "$ROOT" archive --format=tar "$COMMIT" -- \
    VERSION .agents/skills docs/data-governance.md spec/schemas/ingest-request.json \
    | tar -xf - -C "$TMP_SRC" || { echo "package-skills: 导出技能快照失败: $REF" >&2; exit 2; }
  SOURCE_ROOT="$TMP_SRC"
else
  COMMIT="$(git -C "$ROOT" rev-parse HEAD 2>/dev/null || true)"
  [ -n "$COMMIT" ] || { echo "package-skills: 无法解析当前 git 提交" >&2; exit 2; }
  SOURCE_ROOT="$ROOT"
fi
PROJECT_VERSION="$(tr -d '\r\n' < "$SOURCE_ROOT/VERSION" 2>/dev/null || true)"
[ -n "$PROJECT_VERSION" ] || { echo "package-skills: 缺少项目 VERSION" >&2; exit 2; }

python3 - "$SOURCE_ROOT" "$OUT_DIR" "$FORMAT" "$COMMIT" "$PROJECT_VERSION" <<'PY'
from __future__ import annotations

import gzip
import hashlib
import json
import os
import posixpath
import re
import shutil
import subprocess
import sys
import tarfile
import urllib.parse
import zipfile
from pathlib import Path, PurePosixPath
from typing import Dict, List, Optional, Tuple

ROOT = Path(sys.argv[1]).resolve()
OUT_DIR = Path(sys.argv[2]).resolve()
REQUESTED_FORMAT = sys.argv[3]
COMMIT = sys.argv[4]
PROJECT_VERSION = sys.argv[5]
SKILL_VERSION = ''
RELEASE_VERSION = ''

FIXED_MTIME = 1704067200  # 2024-01-01T00:00:00Z，固定时间戳便于重复构建
SKILL_MD_MAX_LINES = 260
DESCRIPTION_MAX_CHARS = 1024

# 每个 skill 的打包与校验配置。copy_* 的源路径相对仓库根，目标路径相对 skill 包根目录。
# 独立交付只包含数据治理 SKILL；检索上下文由 MCP 提供，不再打包检索技能。
SKILL_SPECS = [
    {
        "name": "feedstock-data-governance",
        "copy_files": [
            ("docs/data-governance.md", "references/data-governance.md"),
            ("spec/schemas/ingest-request.json", "references/ingest-request.schema.json"),
        ],
        "copy_dirs": [],
        "exclude": ["tests", "__pycache__", ".DS_Store"],
        "required_dirs": ["references", "scripts", "assets"],
        "required": [
            "SKILL.md",
            "RELEASE-INFO",
            "references/data-governance.md",
            "references/commit-checklist.md",
            "references/ingest-request.schema.json",
            "scripts/check_ingest_request.py",
            "assets/ingest-request.example.json",
            "assets/README.md",
            "assets/example-src/面试/题库.md",
            "assets/example-src/面试/评估表.md",
        ],
        "desc_terms": ["描述符", "快照", "接入", "治理"],
        "content_checks": {
            "SKILL.md": [
                "feedstock-connector-ingest --request",
                "command -v feedstock-connector-ingest",
                "feedstock-connector-download",
                "停止",
                "绝对路径",
                "check_ingest_request.py",
                "数据/项目所属账户",
                "discoverability",
                "完成条件",
                "不读取",
                "运维",
            ],
            "references/commit-checklist.md": [
                "feedstock-connector-ingest --request",
                "command -v feedstock-connector-ingest",
                "停止",
                "绝对路径",
                "check_ingest_request.py",
                "content_hash",
                "数据/项目所属账户",
                "discoverability",
                "不检查连接器状态",
            ],
            "references/data-governance.md": [
                "feedstock-connector-ingest --request",
                "绝对路径",
                "数据/项目所属账户",
                "不包含安装、启动、状态或配置命令",
            ],
            "assets/README.md": ["local_disk_path", "绝对"],
        },
    },
]

SECRET_PATTERNS: List[Tuple[str, re.Pattern]] = [
    ("PAT 形态", re.compile(r"fspat_[A-Za-z0-9_-]{12,}")),
    ("连接器凭据形态", re.compile(r"fsc_[A-Za-z0-9_-]{12,}")),
    ("私钥 PEM", re.compile(r"-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----")),
    ("云访问密钥形态", re.compile(r"\b(?:AKIA|ASIA)[0-9A-Z]{16}\b")),
    ("GitHub token 形态", re.compile(r"\bgh[pousr]_[A-Za-z0-9]{20,}\b")),
    ("长 Bearer token 形态", re.compile(r"Authorization:\s*Bearer\s+[A-Za-z0-9._~+/=-]{24,}")),
]

HOST_PATH_PATTERNS: List[Tuple[str, re.Pattern]] = [
    ("用户主目录", re.compile(r"/home/[A-Za-z0-9._-]+")),
    ("macOS 用户目录", re.compile(r"/Users/[A-Za-z0-9._-]+")),
    ("root 目录", re.compile(r"/root/")),
    ("挂载目录", re.compile(r"/mnt/[A-Za-z0-9._-]+")),
    ("工作区目录", re.compile(r"/workspace/")),
    ("临时目录", re.compile(r"(?<![A-Za-z0-9_])/(?:tmp|var/tmp)/")),
    ("Windows 用户目录", re.compile(r"[A-Za-z]:[/\\]Users[/\\]", re.IGNORECASE)),
    ("私有临时目录", re.compile(r"/(?:private/var|var/folders)/")),
]

# 技能包内容禁止项：连接器安装目录/配置/运行时/凭据、旧技能交付与旧命令。
# 不禁止 `connector`/`feedstock-connector` 本身（合法 CLI 名与归属说明必须保留）；
# 辅助脚本里的凭据检测正则是源码文本，不会被真实凭据形态命中。
FORBIDDEN_PACKAGE_CONTENT: List[Tuple[str, re.Pattern]] = [
    # 只允许本技能自己的名字与全局 CLI 名；其他 feedstock-* 技能/资源（含已下线的检索技能）一律拒绝。
    ("未知 feedstock 技能/资源引用", re.compile(r"feedstock-(?!data-governance\b|connector\b)[a-z][a-z0-9-]*")),
    ("旧技能安装路径", re.compile(r"skills[/\\]feedstock")),
    ("连接器控制/配置/环境文件引用", re.compile(r"\bconnector\.(?:sh|cmd|ps1|json|env)\b")),
    ("安装环境/信息文件引用", re.compile(r"(?<![A-Za-z0-9_])install\.env\b|install-info\.txt")),
    ("PAT 路径引用", re.compile(r"\bpat\.txt\b|data[/\\]secrets")),
    ("通过技能路径定位安装目录", re.compile(r"readlink\s+-f|SKILL_REAL|CONNECTOR_HOME|CONNECTOR_CONFIG|PAT_FILE")),
    (
        "安装目录/默认目录引用",
        re.compile(
            r"\.local/share/feedstock-connector|LOCALAPPDATA[^\n]{0,60}feedstock-connector|连接器安装目录|安装目录",
            re.IGNORECASE,
        ),
    ),
    ("旧连接器启动/配置命令", re.compile(r"feedstock-connector\s+serve\b|(?<![A-Za-z0-9_-])--config(?![A-Za-z0-9_-])")),
    ("旧统一入口运维/业务命令", re.compile(r"feedstock-connector\s+(?:status|start|stop|restart|setup|logs|uninstall|ingest|download)\b")),
    ("运维状态字段引用", re.compile(r"\bstatus --json\b|\bprocess_state\b|\bonline=true\b")),
    ("PAT 命令行/赋值用法", re.compile(r"PAT\s*=|--pat(?:-file)?\b")),
    (
        "连接器运行时/控制入口引用",
        re.compile(r"connector-control|feedstock-connector-tray|WindowsApps|\b(?:server|cli)\.js\b|\bnode\.exe\b|\.cjs\b"),
    ),
]

FORBIDDEN_PACKAGE_PATHS: List[Tuple[str, re.Pattern]] = [
    ("未知 feedstock 资源路径", re.compile(r"feedstock-(?!data-governance\b|connector\b)[a-z][a-z0-9-]*")),
    ("旧技能安装布局", re.compile(r"(?:^|/)skills(?:/|$)")),
    (
        "连接器控制/配置/环境文件",
        re.compile(r"(?:^|/)(?:connector\.(?:sh|cmd|ps1|json|env)|install\.env|install-info\.txt|pat\.txt|connector-control(?:\.sh|\.ps1)?)$"),
    ),
    ("秘密目录", re.compile(r"(?:^|/)secrets(?:/|$)")),
    (
        "连接器程序",
        re.compile(r"(?:^|/)(?:feedstock-connector(?:\.cmd|\.ps1|\.cjs|\.sh)?|feedstock-connector-tray(?:\.cmd|\.ps1)?|node\.exe|(?:server|cli)\.js)$"),
    ),
]

FENCE_RE = re.compile(r"^\s*(```|~~~)")
LINK_RE = re.compile(r"(!?)\[([^\]]*)\]\(([^)]*)\)")
INLINE_CODE_RE = re.compile(r"`[^`]*`")
SKIP_LINK_PREFIXES = ("#", "http://", "https://", "mailto:", "tel:", "data:")


class PackageError(Exception):
    pass


def fail(message: str) -> None:
    raise PackageError(message)


def info(message: str) -> None:
    print(f"    {message}")


def ok(message: str) -> None:
    print(f"[OK] {message}")


def heading(message: str) -> None:
    print(f"\n== {message} ==")


# ---------------------------------------------------------------------------
# 固定用例（数据治理辅助脚本）
# ---------------------------------------------------------------------------
def run_source_tests() -> None:
    heading("辅助脚本固定用例（先于打包）")
    tests = ROOT / ".agents/skills/feedstock-data-governance/tests/run-tests.py"
    schema = ROOT / "spec/schemas/ingest-request.json"
    if not tests.is_file():
        fail(f"缺少固定用例: {str(tests)}")
    if not schema.is_file():
        fail(f"缺少 schema: {str(schema)}")
    result = subprocess.run(
        [sys.executable, str(tests), "--schema", str(schema)],
        cwd=str(tests.parent.parent),
        text=True,
        capture_output=True,
    )
    if result.returncode != 0:
        print(result.stdout)
        print(result.stderr, file=sys.stderr)
        fail("固定用例未通过；请先修复辅助脚本再打包")
    summary = [line for line in result.stdout.splitlines() if line.strip()][-1]
    ok(f"辅助脚本固定用例：{summary}")


# ---------------------------------------------------------------------------
# 目录复制与 Markdown 链接改写
# ---------------------------------------------------------------------------
def iter_files(base: Path, exclude: Tuple[str, ...]) -> List[Path]:
    paths: List[Path] = []
    for path in sorted(base.rglob("*")):
        if not path.is_file():
            continue
        parts = path.relative_to(base).parts
        if any(part in exclude for part in parts):
            continue
        if path.name == ".DS_Store" or path.suffix == ".pyc":
            continue
        paths.append(path)
    return paths


def copy_file(src: Path, dst: Path) -> None:
    dst.parent.mkdir(parents=True, exist_ok=True)
    shutil.copy2(src, dst)


def build_mappings(spec: dict) -> List[Tuple[str, str]]:
    mappings: List[Tuple[str, str]] = []
    for item in spec.get("copy_files", []):
        mappings.append(item)
    for item in spec.get("copy_dirs", []):
        mappings.append(item)
    mappings.sort(key=lambda pair: len(pair[0]), reverse=True)
    return mappings


def map_repo_target(repo_target: str, mappings: List[Tuple[str, str]]) -> Optional[str]:
    for src, dst in mappings:
        src_norm = posixpath.normpath(src)
        dst_norm = posixpath.normpath(dst)
        if repo_target == src_norm:
            return dst_norm
        if repo_target.startswith(src_norm + "/"):
            return dst_norm + repo_target[len(src_norm):]
    return None


def split_inline_code(line: str) -> List[Tuple[bool, str]]:
    parts: List[Tuple[bool, str]] = []
    last = 0
    for match in INLINE_CODE_RE.finditer(line):
        if match.start() > last:
            parts.append((False, line[last:match.start()]))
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
        return stripped[1:end], stripped[end + 1:]
    pieces = stripped.split(None, 1)
    target = pieces[0]
    rest = (" " + pieces[1]) if len(pieces) > 1 else ""
    return target, rest


def replace_one_link(
    bang: str,
    text: str,
    raw: str,
    repo_dir: str,
    pkg_rel: str,
    mappings: List[Tuple[str, str]],
) -> str:
    original = f"{bang}[{text}]({raw})"
    target, rest = parse_link_raw(raw)
    if not target:
        return original
    if target.startswith(SKIP_LINK_PREFIXES) or target.startswith("/") or any(ch in target for ch in "{}<>$"):
        return original
    path_part = target.split("#", 1)[0].split("?", 1)[0]
    if not path_part:
        return original
    decoded = urllib.parse.unquote(path_part)
    repo_target = posixpath.normpath(posixpath.join(repo_dir, decoded))
    if repo_target == ".." or repo_target.startswith("../") or repo_target.startswith("/"):
        fail(f"{pkg_rel}: 相对链接越出仓库: {target!r}")

    mapped = map_repo_target(repo_target, mappings)
    if mapped is not None:
        start_dir = posixpath.dirname(pkg_rel) or "."
        new_path = posixpath.relpath(mapped, start_dir)
        if new_path == ".":
            new_path = "./"
        if path_part.endswith("/") and not new_path.endswith("/"):
            new_path += "/"
        anchor = ""
        if "#" in target:
            anchor = "#" + target.split("#", 1)[1]
        new_raw = new_path + anchor
        if rest:
            new_raw += rest
        return f"{bang}[{text}]({new_raw})"

    if bang:
        return original
    repo_display = repo_target
    link_text = text.strip()
    if link_text in (path_part.strip(), repo_target, decoded):
        return f"`{repo_display}`"
    return f"{text}（仓库路径 `{repo_display}`）"


def rewrite_markdown(text: str, repo_dir: str, pkg_rel: str, mappings: List[Tuple[str, str]]) -> str:
    out_lines: List[str] = []
    in_fence = False
    fence = ""
    for line in text.splitlines(keepends=True):
        stripped = line.lstrip()
        if not in_fence and (stripped.startswith("```") or stripped.startswith("~~~")):
            in_fence = True
            fence = stripped[:3]
            out_lines.append(line)
            continue
        if in_fence:
            if stripped.startswith(fence):
                in_fence = False
            out_lines.append(line)
            continue
        chunks: List[str] = []
        for is_code, part in split_inline_code(line):
            if is_code:
                chunks.append(part)
            else:
                def repl(match: re.Match, _part: str = part) -> str:
                    return replace_one_link(
                        match.group(1), match.group(2), match.group(3), repo_dir, pkg_rel, mappings
                    )

                chunks.append(LINK_RE.sub(repl, part))
        out_lines.append("".join(chunks))
    return "".join(out_lines)


def stage_skill(spec: dict) -> Path:
    name = spec["name"]
    stage_root = OUT_DIR / ".stage"
    skill_stage = stage_root / name
    if skill_stage.exists():
        shutil.rmtree(skill_stage)
    skill_stage.mkdir(parents=True, exist_ok=True)

    src_root = ROOT / ".agents" / "skills" / name
    if not src_root.is_dir():
        fail(f"缺少 skill 目录: {str(src_root)}")

    origins: Dict[str, str] = {}
    exclude = tuple(spec.get("exclude", []))
    for path in iter_files(src_root, exclude):
        pkg_rel = path.relative_to(src_root).as_posix()
        copy_file(path, skill_stage / pkg_rel)
        origins[pkg_rel] = f".agents/skills/{name}/{pkg_rel}"

    for src_rel, dst_rel in spec.get("copy_files", []):
        src = ROOT / src_rel
        if not src.is_file():
            fail(f"{name}: 缺少待复制的规范/契约文件: {src_rel}")
        copy_file(src, skill_stage / dst_rel)
        origins[dst_rel] = src_rel

    for src_rel, dst_rel in spec.get("copy_dirs", []):
        src_dir = ROOT / src_rel
        if not src_dir.is_dir():
            fail(f"{name}: 缺少待复制的契约目录: {src_rel}")
        for path in iter_files(src_dir, (".DS_Store", "__pycache__")):
            inner = path.relative_to(src_dir).as_posix()
            pkg_rel = f"{dst_rel.rstrip('/')}/{inner}"
            copy_file(path, skill_stage / pkg_rel)
            origins[pkg_rel] = f"{src_rel.rstrip('/')}/{inner}"

    mappings = build_mappings(spec)
    # 技能自身文件保持包内相对链接：把技能源目录前缀映射到包根，避免包内资源链接被改写成仓库路径。
    mappings.append((f".agents/skills/{name}", ""))
    mappings.sort(key=lambda pair: len(pair[0]), reverse=True)
    changed = 0
    for pkg_rel, repo_path in sorted(origins.items()):
        if not pkg_rel.endswith(".md"):
            continue
        path = skill_stage / pkg_rel
        text = path.read_text(encoding="utf-8")
        new_text = rewrite_markdown(text, posixpath.dirname(repo_path), pkg_rel, mappings)
        if new_text != text:
            with open(path, "w", encoding="utf-8", newline="\n") as handle:
                handle.write(new_text)
            changed += 1

    (skill_stage / 'RELEASE-INFO').write_text(
        "\n".join([
            "name=" + name,
            "format=1",
            "version=" + SKILL_VERSION,
            "release_version=" + RELEASE_VERSION,
            "project_version=" + PROJECT_VERSION,
            "commit=" + COMMIT,
            "",
        ]),
        encoding="utf-8",
    )
    set_fixed_mtimes(skill_stage)
    info(f"{name}: 复制 {len(origins)} 个文件，改写 {changed} 个 Markdown 的跨文档链接")
    return skill_stage


def set_fixed_mtimes(root: Path) -> None:
    for path in sorted(root.rglob("*"), reverse=True):
        os.utime(path, (FIXED_MTIME, FIXED_MTIME))
    os.utime(root, (FIXED_MTIME, FIXED_MTIME))


# ---------------------------------------------------------------------------
# 包内容校验
# ---------------------------------------------------------------------------
def strip_code_lines(text: str):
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
        yield lineno, line


def extract_markdown_links(text: str) -> List[Tuple[int, str]]:
    links: List[Tuple[int, str]] = []
    for lineno, line in strip_code_lines(text):
        for is_code, part in split_inline_code(line):
            if is_code:
                continue
            for match in LINK_RE.finditer(part):
                raw = match.group(3)
                target, _rest = parse_link_raw(raw)
                if target:
                    links.append((lineno, target))
    return links


def check_links(skill_root: Path) -> int:
    count = 0
    root_resolved = skill_root.resolve()
    for md in sorted(skill_root.rglob("*.md")):
        md_rel = md.relative_to(skill_root).as_posix()
        text = md.read_text(encoding="utf-8")
        for lineno, target in extract_markdown_links(text):
            if target.startswith(SKIP_LINK_PREFIXES) or any(ch in target for ch in "{}<>$"):
                continue
            path_part = urllib.parse.unquote(target.split("#", 1)[0].split("?", 1)[0])
            if not path_part:
                continue
            if path_part.startswith("/"):
                fail(f"{md_rel}:{lineno}: 包内出现绝对路径链接: {target!r}")
            resolved = (md.parent / path_part).resolve()
            try:
                resolved.relative_to(root_resolved)
            except ValueError:
                fail(f"{md_rel}:{lineno}: 链接越出包目录: {target!r}")
            if not resolved.exists():
                fail(f"{md_rel}:{lineno}: 包内链接目标不存在: {target!r}")
            count += 1
    return count


def parse_frontmatter(text: str, rel_path: str) -> Dict[str, str]:
    lines = text.splitlines()
    if not lines or lines[0].strip() != "---":
        fail(f"{rel_path}: 缺少 YAML frontmatter 起始 ---")
    end = None
    for index in range(1, len(lines)):
        if lines[index].strip() == "---":
            end = index
            break
    if end is None:
        fail(f"{rel_path}: 缺少 YAML frontmatter 结束 ---")
    fm_lines = lines[1:end]
    data: Dict[str, str] = {}
    for line in fm_lines:
        if not line.strip() or line.lstrip().startswith("#"):
            continue
        if line[0].isspace():
            fail(f"{rel_path}: frontmatter 不支持嵌套/多行缩进写法")
        if ":" not in line:
            fail(f"{rel_path}: frontmatter 行缺少冒号: {line!r}")
        key, value = line.split(":", 1)
        key = key.strip()
        value = value.strip()
        if not re.fullmatch(r"[A-Za-z0-9_-]+", key):
            fail(f"{rel_path}: frontmatter 键名非法: {key!r}")
        if key in data:
            fail(f"{rel_path}: frontmatter 键重复: {key}")
        if value.startswith('"') and value.endswith('"'):
            try:
                value = json.loads(value)
            except json.JSONDecodeError as exc:
                fail(f"{rel_path}: frontmatter 双引号值无法解析: {exc}")
        elif value.startswith("'") and value.endswith("'"):
            value = value[1:-1]
        data[key] = value

    try:
        import yaml  # type: ignore
    except ImportError:
        yaml = None
    if yaml is not None:
        try:
            loaded = yaml.safe_load("\n".join(fm_lines))
        except Exception as exc:  # noqa: BLE001 - 将 YAML 解析错误转成可读失败
            fail(f"{rel_path}: frontmatter 不是合法 YAML: {exc}")
        if not isinstance(loaded, dict):
            fail(f"{rel_path}: frontmatter 顶层必须是映射")
        for key in ("name", "description"):
            if key in data and loaded.get(key) != data[key]:
                fail(f"{rel_path}: frontmatter {key} 的简易解析与 YAML 解析不一致")
    return data


def check_frontmatter(skill_root: Path, spec: dict) -> None:
    path = skill_root / "SKILL.md"
    text = path.read_text(encoding="utf-8")
    data = parse_frontmatter(text, "SKILL.md")
    name = data.get("name")
    if name != spec["name"]:
        fail(f"SKILL.md frontmatter name 应为 {spec['name']!r}，实际为 {name!r}")
    if not re.fullmatch(r"[a-z0-9]+(?:-[a-z0-9]+)*", name or "") or len(name or "") > 64:
        fail(f"SKILL.md frontmatter name 不符合 Agent Skills 命名约定: {name!r}")
    version = data.get("version")
    if not isinstance(version, str) or not re.fullmatch(r"\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?", version):
        fail(f"SKILL.md frontmatter version 缺失或非法: {version!r}")
    description = data.get("description")
    if not isinstance(description, str) or not description.strip():
        fail("SKILL.md frontmatter 缺少非空 description")
    if len(description) > DESCRIPTION_MAX_CHARS:
        fail(f"SKILL.md description 过长（{len(description)} > {DESCRIPTION_MAX_CHARS}）")
    missing_terms = [term for term in spec.get("desc_terms", []) if term not in description]
    if missing_terms:
        fail(f"SKILL.md description 缺少触发分支关键词: {missing_terms}")
    if str(data.get("disable-model-invocation", "")).lower() == "true":
        fail("SKILL.md 必须为 model-invoked（不能设置 disable-model-invocation: true）")
    if "allowed-tools" in data:
        fail("SKILL.md 不应限制 allowed-tools；工具权限由 MCP/中心裁决")

    lines = text.splitlines()
    if len(lines) > SKILL_MD_MAX_LINES:
        fail(f"SKILL.md 共 {len(lines)} 行，超过预算 {SKILL_MD_MAX_LINES} 行；资源应拆分到 references/scripts/assets")
    body = "\n".join(lines[1:])
    if "## " not in body:
        fail("SKILL.md 缺少工作流/资源分节")
    info(
        f"{spec['name']}: frontmatter 有效（name={name}，description {len(description)} 字符，"
        f"触发词 {len(spec.get('desc_terms', []))} 项，SKILL.md {len(lines)} 行）"
    )


def check_structure(skill_root: Path, spec: dict) -> None:
    for dirname in spec.get("required_dirs", []):
        if not (skill_root / dirname).is_dir():
            fail(f"{spec['name']}: 缺少目录 {dirname}/")
    for item in spec["required"]:
        path = skill_root / item
        if not path.is_file():
            fail(f"{spec['name']}: 包内缺少必需文件 {item}")
    for path in sorted(skill_root.rglob("*")):
        if path.is_symlink():
            fail(f"{spec['name']}: 包内不应包含符号链接: {path.relative_to(skill_root).as_posix()}")
        if not path.is_file():
            continue
        rel_path = path.relative_to(skill_root).as_posix()
        if path.suffix == ".pyc" or "__pycache__" in rel_path.split("/"):
            fail(f"{spec['name']}: 包内不应包含 Python 缓存: {rel_path}")
        if rel_path == "tests" or rel_path.startswith("tests/") or "/tests/" in rel_path:
            fail(f"{spec['name']}: 包内不应包含 tests/: {rel_path}")
        if path.name in (".DS_Store", ".gitkeep"):
            fail(f"{spec['name']}: 包内不应包含无关文件: {rel_path}")

    for rel_path, terms in spec.get("content_checks", {}).items():
        text = (skill_root / rel_path).read_text(encoding="utf-8")
        missing = [term for term in terms if term not in text]
        if missing:
            fail(f"{spec['name']}: {rel_path} 缺少预期内容: {missing}")

def check_governance_content(skill_root: Path) -> None:
    packed_doc = skill_root / "references" / "data-governance.md"
    text = packed_doc.read_text(encoding="utf-8")
    for marker in (
        "## 1. 目的、范围与关系",
        "## 9. 提交前检查清单与可执行检查",
        "## 12. 升级路径与责任",
        "## 附录 A",
    ):
        if marker not in text:
            fail(f"数据治理规范副本缺少章节: {marker}")
    if "../../../docs/data-governance.md" in text:
        fail("数据治理规范副本中仍残留仓库相对路径链接")
    source_schema = ROOT / "spec/schemas/ingest-request.json"
    packed_schema = skill_root / "references/ingest-request.schema.json"
    if source_schema.read_bytes() != packed_schema.read_bytes():
        fail("包内 ingest-request schema 与仓库 spec/schemas/ingest-request.json 不一致")
    helper = skill_root / "scripts/check_ingest_request.py"
    if not os.access(helper, os.X_OK):
        fail("包内 scripts/check_ingest_request.py 缺少可执行权限")
    result = subprocess.run(
        [sys.executable, str(helper), "assets/ingest-request.example.json"],
        cwd=str(skill_root),
        text=True,
        capture_output=True,
    )
    if result.returncode != 0 or "[OK]" not in result.stdout or "2 个文件" not in result.stdout:
        fail(f"包内校验脚本对示例失败: rc={result.returncode}; {result.stdout.strip()} {result.stderr.strip()}")
    info("数据治理包：规范副本/ schema 副本与仓库一致，包内校验脚本对示例返回 [OK]")


def scan_secrets_and_paths(skill_root: Path) -> None:
    root_patterns = [
        ("仓库绝对路径", re.compile(re.escape(str(ROOT)))),
        ("仓库父目录", re.compile(re.escape(str(ROOT.parent)))),
    ]
    patterns = SECRET_PATTERNS + HOST_PATH_PATTERNS + root_patterns
    files = [path for path in sorted(skill_root.rglob("*")) if path.is_file()]
    for path in files:
        rel_path = path.relative_to(skill_root).as_posix()
        text = path.read_text(encoding="utf-8", errors="replace")
        for label, pattern in patterns:
            match = pattern.search(text)
            if match:
                fail(f"{rel_path}: 疑似包含{label}（已拒绝打包；不输出匹配内容）")
    info(f"秘密与本机绝对路径扫描：{len(files)} 个文件通过")


def check_package_hygiene(skill_root: Path, spec: dict) -> None:
    """包内只允许治理 SKILL 清单文件，且不得出现连接器配置/运行时/安装目录/检索技能/旧命令。"""
    allowed_files = set(spec["required"])
    files = [path for path in sorted(skill_root.rglob("*")) if path.is_file()]
    seen_files: List[str] = []
    for path in files:
        rel_path = path.relative_to(skill_root).as_posix()
        seen_files.append(rel_path)
        if rel_path not in allowed_files:
            fail(f"{spec['name']}: 包内出现清单外文件（可能混入连接器运行时/配置/秘密）: {rel_path}")
        for label, pattern in FORBIDDEN_PACKAGE_PATHS:
            if pattern.search(rel_path):
                fail(f"{spec['name']}: 包内路径命中禁止项【{label}】: {rel_path}")
        text = path.read_text(encoding="utf-8", errors="replace")
        for label, pattern in FORBIDDEN_PACKAGE_CONTENT:
            if pattern.search(text):
                fail(f"{rel_path}: 疑似包含{label}（已拒绝打包；不输出匹配内容）")
    missing = sorted(allowed_files - set(seen_files))
    if missing:
        fail(f"{spec['name']}: 包内缺少必需文件: {missing}")
    info(f"连接器内容/安装路径/检索技能扫描：{len(files)} 个文件通过（仅允许治理 SKILL 清单文件）")


def validate_package(skill_root: Path, spec: dict) -> None:
    check_structure(skill_root, spec)
    check_frontmatter(skill_root, spec)
    link_count = check_links(skill_root)
    scan_secrets_and_paths(skill_root)
    check_package_hygiene(skill_root, spec)
    check_governance_content(skill_root)
    info(f"{spec['name']}: 包内相对链接 {link_count} 条均可解析")


# ---------------------------------------------------------------------------
# 压缩与解压校验
# ---------------------------------------------------------------------------
def write_python_zip(stage_root: Path, skill_name: str, archive: Path) -> None:
    date_time = (2024, 1, 1, 0, 0, 0)
    with zipfile.ZipFile(archive, "w", compression=zipfile.ZIP_DEFLATED, compresslevel=9) as zf:
        for path in sorted((stage_root / skill_name).rglob("*")):
            arcname = path.relative_to(stage_root).as_posix()
            if path.is_dir():
                entry = zipfile.ZipInfo(arcname.rstrip("/") + "/", date_time=date_time)
                entry.external_attr = (0o40755 << 16) | 0x10
                entry.compress_type = zipfile.ZIP_STORED
                zf.writestr(entry, b"")
            else:
                entry = zipfile.ZipInfo(arcname, date_time=date_time)
                entry.external_attr = (os.stat(path).st_mode & 0o777) << 16
                entry.compress_type = zipfile.ZIP_DEFLATED
                zf.writestr(entry, path.read_bytes())


def write_tar_gz(stage_root: Path, skill_name: str, archive: Path) -> None:
    with open(archive, "wb") as raw:
        with gzip.GzipFile(fileobj=raw, mode="wb", mtime=FIXED_MTIME) as gz:
            with tarfile.open(fileobj=gz, mode="w", format=tarfile.PAX_FORMAT) as tf:
                for path in sorted((stage_root / skill_name).rglob("*")):
                    arcname = path.relative_to(stage_root).as_posix()
                    tarinfo = tf.gettarinfo(str(path), arcname=arcname)
                    tarinfo.mtime = FIXED_MTIME
                    tarinfo.uid = 0
                    tarinfo.gid = 0
                    tarinfo.uname = ""
                    tarinfo.gname = ""
                    tarinfo.pax_headers = {}
                    if path.is_file():
                        with open(path, "rb") as handle:
                            tf.addfile(tarinfo, handle)
                    else:
                        tf.addfile(tarinfo)


def build_archive(stage_root: Path, skill_name: str, fmt: str) -> Path:
    archive_stem = f"{skill_name}-{RELEASE_VERSION}"
    if fmt == "zip":
        archive = OUT_DIR / f"{archive_stem}.zip"
        write_python_zip(stage_root, skill_name, archive)
        return archive
    if fmt == "tar.gz":
        archive = OUT_DIR / f"{archive_stem}.tar.gz"
        write_tar_gz(stage_root, skill_name, archive)
        return archive
    fail(f"未知压缩格式: {fmt}")
    return OUT_DIR / archive_stem  # 不可达


def safe_target(base: Path, name: str) -> Path:
    pure = PurePosixPath(name)
    if name.startswith("/") or ".." in pure.parts or not pure.parts:
        fail(f"压缩包包含不安全路径: {name!r}")
    target = (base / Path(*pure.parts)).resolve()
    try:
        target.relative_to(base.resolve())
    except ValueError:
        fail(f"压缩包路径越出解压目录: {name!r}")
    return target


def extract_archive(archive: Path, skill_name: str, unpack_root: Path) -> Path:
    if unpack_root.exists():
        shutil.rmtree(unpack_root)
    unpack_root.mkdir(parents=True, exist_ok=True)
    names: List[str] = []

    if archive.name.endswith(".zip"):
        try:
            zf = zipfile.ZipFile(archive)
        except zipfile.BadZipFile as exc:
            fail(f"压缩包损坏: {str(archive)}: {exc}")
        with zf:
            bad = zf.testzip()
            if bad is not None:
                fail(f"压缩包 CRC 校验失败: {str(archive)} 内 {bad}")
            infos = zf.infolist()
            names = [item.filename for item in infos]
            for item in infos:
                target = safe_target(unpack_root, item.filename)
                if item.is_dir():
                    target.mkdir(parents=True, exist_ok=True)
                    continue
                mode = (item.external_attr >> 16) & 0o170000
                if mode == 0o120000:
                    fail(f"压缩包不应包含符号链接: {item.filename}")
                target.parent.mkdir(parents=True, exist_ok=True)
                with zf.open(item) as src, open(target, "wb") as dst:
                    shutil.copyfileobj(src, dst)
                perms = (item.external_attr >> 16) & 0o777
                if perms:
                    os.chmod(target, perms)
    else:
        try:
            tf = tarfile.open(archive, "r:gz")
        except tarfile.TarError as exc:
            fail(f"压缩包损坏: {str(archive)}: {exc}")
        with tf:
            members = tf.getmembers()
            names = [item.name for item in members]
            for item in members:
                target = safe_target(unpack_root, item.name)
                if item.isdir():
                    target.mkdir(parents=True, exist_ok=True)
                    os.chmod(target, item.mode & 0o777)
                    continue
                if item.issym() or item.islnk():
                    fail(f"压缩包不应包含链接: {item.name}")
                if not item.isfile():
                    continue
                target.parent.mkdir(parents=True, exist_ok=True)
                source = tf.extractfile(item)
                if source is None:
                    fail(f"无法读取压缩包条目: {item.name}")
                with source, open(target, "wb") as dst:
                    shutil.copyfileobj(source, dst)
                os.chmod(target, item.mode & 0o777)

    tops = set()
    for name in names:
        pure = PurePosixPath(name)
        if pure.parts:
            tops.add(pure.parts[0])
    if tops != {skill_name}:
        fail(f"压缩包顶层结构异常: 期望仅 {skill_name}/，实际 {sorted(tops)}")
    for name in names:
        if "tests/" in name or "__pycache__" in name or name.endswith(".pyc"):
            fail(f"压缩包不应包含: {name}")
    return unpack_root / skill_name


def archive_summary(archive: Path, unpacked_root: Path) -> Tuple[int, int, str]:
    files = [path for path in unpacked_root.rglob("*") if path.is_file()]
    size = archive.stat().st_size
    sha = hashlib.sha256(archive.read_bytes()).hexdigest()
    return len(files), size, sha


# ---------------------------------------------------------------------------
# 主流程
# ---------------------------------------------------------------------------
def choose_format(requested: str) -> str:
    if requested == "auto":
        return "zip"
    return requested


def main() -> int:
    global SKILL_VERSION, RELEASE_VERSION
    fmt = choose_format(REQUESTED_FORMAT)
    if fmt == "zip":
        info("使用 Python zipfile 生成 .zip")
    else:
        info("使用 Python tarfile 生成 .tar.gz")

    OUT_DIR.mkdir(parents=True, exist_ok=True)
    # 清理输出目录中旧的 feedstock skill 包产物与临时校验目录；成功后只保留本次治理归档。
    for path in sorted(OUT_DIR.iterdir()):
        name = path.name
        if name in (".stage", "unpacked") and path.is_dir():
            shutil.rmtree(path)
        elif path.is_file() and name.startswith("feedstock-") and name.endswith((".zip", ".tar.gz")):
            path.unlink()

    run_source_tests()

    heading("打包与解压校验")
    summary_lines: List[str] = []
    for spec in SKILL_SPECS:
        name = spec["name"]
        heading(f"{name}")
        skill_md = ROOT / '.agents' / 'skills' / name / 'SKILL.md'
        if not skill_md.is_file():
            fail(f"缺少 skill 目录: {str(skill_md.parent)}")
        frontmatter = parse_frontmatter(skill_md.read_text(encoding='utf-8'), 'SKILL.md')
        SKILL_VERSION = str(frontmatter.get('version', '')).strip()
        if not re.fullmatch(r"\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?", SKILL_VERSION):
            fail(f"SKILL.md frontmatter version 缺失或非法: {SKILL_VERSION!r}")
        RELEASE_VERSION = f"{SKILL_VERSION}-{COMMIT[:9]}"
        stage_root = OUT_DIR / ".stage"
        stage_root.mkdir(parents=True, exist_ok=True)
        stage_skill(spec)
        archive = build_archive(stage_root, name, fmt)
        info(f"压缩包: {str(archive)}")

        unpack_root = OUT_DIR / "unpacked" / name
        unpacked_skill = extract_archive(archive, name, unpack_root)
        # 校验解压后的包内容（链接、frontmatter、秘密、路径、连接器内容、辅助脚本）
        validate_package(unpacked_skill, spec)
        file_count, size, sha = archive_summary(archive, unpacked_skill)
        summary_lines.append(f"{str(archive)}  {file_count} 个文件  {size} 字节  sha256={sha}")
        ok(f"{name}: {SKILL_VERSION} / {RELEASE_VERSION}（{file_count} 个文件，{size} 字节，sha256={sha}）")

    for path in (OUT_DIR / ".stage", OUT_DIR / "unpacked"):
        if path.exists():
            shutil.rmtree(path)

    heading("结果")
    for line in summary_lines:
        print(f"  - {line}")
    ok(f"数据治理 SKILL 包已生成并完成解压校验（应用版本 {SKILL_VERSION}，发布版本 {RELEASE_VERSION}）；输出目录只保留本次归档（{OUT_DIR}，不入库）")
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
    except Exception as exc:  # noqa: BLE001 - 打包脚本需给出非零退出与安全错误
        print(f"[FAIL] 未预期错误 {type(exc).__name__}: {exc}", file=sys.stderr)
        sys.exit(1)
PY
