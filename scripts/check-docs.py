#!/usr/bin/env python3
"""文档与当前状态门禁：README/AGENTS 入口预算、Markdown 相对链接、历史信息回流。

说明：
- 链接检查只检查仓库跟踪/未忽略的 Markdown（跳过 .scratch、tmp、构建产物与依赖目录）。
- 历史信息检查覆盖文档、代码、配置与脚本；策略文件只允许明确列出“不做兼容”的当前决策。
- 跳过 fenced code block、行内 code、外链（http/https/mailto）、纯锚点与带占位符的链接。
- 链接只校验目标文件/目录存在，不校验锚点；文档内章节锚点按需人工维护。
"""
from __future__ import annotations

import re
import subprocess
import sys
import urllib.parse
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
README_MAX_LINES = 120
AGENTS_MAX_LINES = 180
SKIP_PATH_PARTS = {
    ".scratch",
    "node_modules",
    ".venv",
    "dist-package",
    ".browser-tmp",
    "tmp",
}
SKIP_PREFIXES = ("web/dist/", "src/connector/dist/")

LINK_RE = re.compile(r"!?\[[^\]]*\]\(([^)]+)\)")
INLINE_CODE_RE = re.compile(r"`[^`]*`")

# 当前状态文档不允许保留过程历史或旧兼容说明。
# 策略文件只允许明确列出“不做兼容”的当前决策，不按整文件放行。
POLICY_ALLOW_FILES = {
    "AGENTS.md",
    "docs/current.md",
    "spec/versioning.md",
    "docs/playbooks/agent-fullstack-delivery.md",
}
POLICY_ALLOW_LINE = re.compile(
    r"兼容性策略|当前不提供 v1 以外的兼容层|稳定版本发布前不做兼容|稳定版前不保留历史兼容|"
    r"擅自扩范围 \| 顺手重构无关模块、加兼容层|不保留旧参数别名/旧数据兼容|"
    r"稳定版前维护旧参数/旧数据兼容层与迁移"
)
HISTORY_PATTERNS = [
    (re.compile(r"\bT\d{2}\b|\bT\d{2}[A-Za-z_]"), "历史票据编号"),
    (re.compile(r"worktree", re.IGNORECASE), "历史 worktree 引用"),
    (re.compile(r"历史方案"), "历史方案"),
    (re.compile(r"旧分支"), "旧分支记录"),
    (re.compile(r"考虑过的替代方案"), "已否决方案记录"),
    (re.compile(r"此前"), "此前状态描述"),
    (re.compile(r"历史验收"), "历史验收过程"),
    (re.compile(r"旧参数别名"), "旧参数别名"),
    (re.compile(r"兼容层"), "兼容层说明"),
    (re.compile(r"notes 3\.\d|notes/implementation\.md"), "已删除的实现笔记引用"),
    (re.compile(r"\bTestT\d{2}"), "历史测试函数名"),
    (re.compile(r"\bt\d{2}[A-Za-z_]"), "历史测试辅助函数名"),
]

HISTORY_SKIP_FILES = {"scripts/check-docs.py"}
HISTORY_EXTS = {".md", ".json", ".yaml", ".yml", ".js", ".cjs", ".mjs", ".ts", ".tsx", ".go", ".py", ".sh", ".ps1", ".sql", ".css", ".html"}


def markdown_files() -> list[Path]:
    try:
        out = subprocess.run(
            ["git", "-C", str(ROOT), "ls-files", "--cached", "--others", "--exclude-standard", "--", "*.md"],
            check=True,
            capture_output=True,
            text=True,
        ).stdout
    except (OSError, subprocess.CalledProcessError) as exc:
        print(f"docs-check: 无法枚举 Markdown 文件: {exc}", file=sys.stderr)
        sys.exit(2)
    files: list[Path] = []
    for rel in sorted(set(out.splitlines())):
        if not rel:
            continue
        parts = rel.split("/")
        if any(part in SKIP_PATH_PARTS for part in parts):
            continue
        if rel.startswith(SKIP_PREFIXES):
            continue
        p = ROOT / rel
        if p.is_file():
            files.append(p)
    return files


def strip_code(lines: list[str]) -> list[tuple[int, str]]:
    """返回 (1-based 行号, 去掉 fenced code 与行内 code 后的文本)。"""
    result: list[tuple[int, str]] = []
    in_fence = False
    fence = ""
    for idx, line in enumerate(lines, start=1):
        stripped = line.lstrip()
        if not in_fence and (stripped.startswith("```") or stripped.startswith("~~~")):
            in_fence = True
            fence = stripped[:3]
            continue
        if in_fence:
            if stripped.startswith(fence):
                in_fence = False
            continue
        result.append((idx, INLINE_CODE_RE.sub("", line)))
    return result


def check_links(files: list[Path]) -> tuple[int, list[str]]:
    errors: list[str] = []
    total = 0
    for md in files:
        rel_md = md.relative_to(ROOT)
        lines = md.read_text(encoding="utf-8").splitlines()
        for lineno, text in strip_code(lines):
            for m in LINK_RE.finditer(text):
                raw = m.group(1).strip()
                if raw.startswith("<") and ">" in raw:
                    raw = raw[1 : raw.index(">")]
                else:
                    raw = raw.split()[0] if raw else ""
                if not raw:
                    continue
                if raw.startswith(("#", "http://", "https://", "mailto:", "tel:", "data:")):
                    continue
                if any(ch in raw for ch in "{}<>$"):
                    continue
                target = urllib.parse.unquote(raw.split("#", 1)[0].split("?", 1)[0])
                if not target or target.startswith("/"):
                    continue
                total += 1
                resolved = (md.parent / target).resolve()
                try:
                    resolved.relative_to(ROOT.resolve())
                except ValueError:
                    errors.append(f"{rel_md}:{lineno}: 链接越出仓库: {raw}")
                    continue
                if not resolved.exists():
                    errors.append(f"{rel_md}:{lineno}: 链接目标不存在: {raw}")
    return total, errors


def history_text_files() -> list[Path]:
    try:
        out = subprocess.run(
            ["git", "-C", str(ROOT), "ls-files", "--cached", "--others", "--exclude-standard"],
            check=True,
            capture_output=True,
            text=True,
        ).stdout
    except (OSError, subprocess.CalledProcessError) as exc:
        print(f"docs-check: 无法枚举文件: {exc}", file=sys.stderr)
        sys.exit(2)
    files: list[Path] = []
    for rel in sorted(set(out.splitlines())):
        if not rel:
            continue
        parts = rel.split("/")
        if any(part in SKIP_PATH_PARTS for part in parts):
            continue
        if rel.startswith(SKIP_PREFIXES) or rel in HISTORY_SKIP_FILES:
            continue
        p = ROOT / rel
        if p.is_file() and p.suffix in HISTORY_EXTS:
            files.append(p)
    return files


def check_current_state(files: list[Path]) -> list[str]:
    errors: list[str] = []
    for path in files:
        rel = path.relative_to(ROOT).as_posix()
        lines = path.read_text(encoding="utf-8", errors="ignore").splitlines()
        iterable = strip_code(lines) if path.suffix == ".md" else list(enumerate(lines, start=1))
        for lineno, text in iterable:
            for pattern, label in HISTORY_PATTERNS:
                if not pattern.search(text):
                    continue
                if rel in POLICY_ALLOW_FILES and label in {"旧参数别名", "兼容层说明"} and POLICY_ALLOW_LINE.search(text):
                    continue
                errors.append(f"{rel}:{lineno}: 出现{label}；当前文档只保留最新状态与最终决策")
    return errors


def check_entry_budgets() -> list[str]:
    errors: list[str] = []
    readme = ROOT / "README.md"
    agents = ROOT / "AGENTS.md"
    if not readme.is_file():
        errors.append("缺少 README.md")
    if not agents.is_file():
        errors.append("缺少 AGENTS.md")
    if agents.is_symlink():
        errors.append("AGENTS.md 应为独立文件（agent 入口），不应为符号链接")
    for path, limit, name in ((readme, README_MAX_LINES, "README.md"), (agents, AGENTS_MAX_LINES, "AGENTS.md")):
        if not path.is_file():
            continue
        lines = len(path.read_text(encoding="utf-8").splitlines())
        if lines > limit:
            errors.append(f"{name} 共 {lines} 行，超过入口预算 {limit} 行；细节请下沉到 docs/ 并用指针链接")
    if readme.is_file() and agents.is_file():
        rtext = readme.read_text(encoding="utf-8")
        atext = agents.read_text(encoding="utf-8")
        if "AGENTS.md" not in rtext:
            errors.append("README.md 未指向 AGENTS.md（agent 工作入口）")
        if "README.md" not in atext:
            errors.append("AGENTS.md 未指向 README.md（项目入口）")
        docs_index = ROOT / "docs/README.md"
        if docs_index.is_file():
            dtext = docs_index.read_text(encoding="utf-8")
            if "../README.md" not in dtext or "../AGENTS.md" not in dtext:
                errors.append("docs/README.md 应同时指向 ../README.md 与 ../AGENTS.md")
    return errors


def main() -> int:
    files = markdown_files()
    total_links, link_errors = check_links(files)
    errors = check_entry_budgets() + link_errors + check_current_state(history_text_files())
    readme_lines = len((ROOT / "README.md").read_text(encoding="utf-8").splitlines()) if (ROOT / "README.md").is_file() else 0
    agents_lines = len((ROOT / "AGENTS.md").read_text(encoding="utf-8").splitlines()) if (ROOT / "AGENTS.md").is_file() else 0
    if errors:
        print(f"docs-check: FAIL（{len(files)} 个 Markdown，{total_links} 条相对链接，{len(errors)} 个问题）", file=sys.stderr)
        for err in errors:
            print(f"  - {err}", file=sys.stderr)
        return 1
    print(f"docs-check: OK（{len(files)} 个 Markdown，{total_links} 条相对链接；README {readme_lines}/{README_MAX_LINES} 行，AGENTS {agents_lines}/{AGENTS_MAX_LINES} 行）")
    return 0


if __name__ == "__main__":
    sys.exit(main())
