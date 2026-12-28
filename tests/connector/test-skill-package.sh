#!/usr/bin/env bash
# SKILL 包独立交付的轻量校验：
# - 只生成 feedstock-data-governance-<release-version>.zip（或显式 --format tar.gz 时的对应归档），清理旧技能包产物；
# - 包内无检索技能、无连接器运行时/配置/秘密、无安装路径与旧命令；
# - 包内 CLI-only 内容、frontmatter 与行数预算满足要求；
# - 运行数据治理 SKILL 固定用例与包内校验脚本。
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
TOOLCHAIN_ENV="${FEEDSTOCK_TOOLCHAIN_ENV:-$ROOT/tmp/.toolchain/env.sh}"
if [ -f "$TOOLCHAIN_ENV" ]; then
  # shellcheck disable=SC1090
  source "$TOOLCHAIN_ENV"
fi

fail() { echo "[FAIL] $*" >&2; exit 1; }
ok() { echo "[OK] $*"; }

command -v python3 >/dev/null 2>&1 || fail "需要 python3（3.8+）"

mkdir -p "$ROOT/tmp"
WORK="$(mktemp -d "$ROOT/tmp/.skill-package-test.XXXXXX")"
cleanup() { rm -rf "$WORK"; }
trap cleanup EXIT

OUT="$WORK/out"
EXTRACT="$WORK/extract"
LOG="$WORK/package.log"
SKILL_VERSION="$(sed -n 's/^version:[[:space:]]*//p' "$ROOT/.agents/skills/feedstock-data-governance/SKILL.md" | head -n1 | tr -d '\r')"
SKILL_COMMIT="$(git -C "$ROOT" rev-parse --short=9 HEAD)"
SKILL_RELEASE="${SKILL_VERSION}-${SKILL_COMMIT}"
mkdir -p "$OUT"

# 预置旧技能包产物与临时目录，验证打包脚本会清理（在临时目录里做，不污染默认输出目录）。
: > "$OUT/feedstock-retrieval.zip"
: > "$OUT/feedstock-retrieval.tar.gz"
: > "$OUT/feedstock-data-governance.tar.gz"
mkdir -p "$OUT/unpacked/feedstock-retrieval" "$OUT/.stage"
: > "$OUT/unpacked/feedstock-retrieval/SKILL.md"
: > "$OUT/.stage/stale.txt"

echo "== 运行 scripts/package-skills.sh --out-dir <临时目录> =="
if ! bash "$ROOT/scripts/package-skills.sh" --out-dir "$OUT" >"$LOG" 2>&1; then
  cat "$LOG" >&2
  fail "package-skills.sh 失败"
fi
ok "package-skills.sh 退出码 0"

entries="$(find "$OUT" -mindepth 1 -maxdepth 1 -printf '%f\n' | sort)"
if [ "$entries" != "feedstock-data-governance-${SKILL_RELEASE}.zip" ]; then
  fail "输出目录应只保留 feedstock-data-governance-${SKILL_RELEASE}.zip，实际为: $(echo "$entries" | tr '\n' ' ')"
fi
ok "输出目录只保留 feedstock-data-governance-${SKILL_RELEASE}.zip（旧产物已清理）"

echo "== 校验压缩包清单、禁止模式与 CLI-only 内容 =="
python3 - "$ROOT" "$OUT" "$EXTRACT" "$SKILL_RELEASE" <<'PY'
from __future__ import annotations

import ast
import re
import sys
import zipfile
from pathlib import Path

ROOT = Path(sys.argv[1]).resolve()
OUT = Path(sys.argv[2]).resolve()
EXTRACT = Path(sys.argv[3]).resolve()
RELEASE = sys.argv[4]
SKILL = "feedstock-data-governance"
ARCHIVE = OUT / f"{SKILL}-{RELEASE}.zip"

EXPECTED_FILES = sorted(
    [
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
    ]
)

# 文件路径禁止项：连接器运行时/控制入口/配置/秘密、旧技能安装布局、检索技能。
FORBIDDEN_PATHS = [
    ("检索技能", re.compile(r"feedstock-retrieval")),
    ("未知 feedstock 资源路径", re.compile(r"feedstock-(?!data-governance\b|connector\b)[a-z][a-z0-9-]*")),
    ("旧技能安装布局", re.compile(r"(?:^|/)skills(?:/|$)")),
    ("连接器控制/配置/环境文件", re.compile(r"(?:^|/)(?:connector\.(?:sh|cmd|ps1|json|env)|install\.env|install-info\.txt|pat\.txt|connector-control(?:\.sh|\.ps1)?)$")),
    ("秘密目录", re.compile(r"(?:^|/)secrets(?:/|$)")),
    ("连接器程序", re.compile(r"(?:^|/)(?:feedstock-connector(?:\.cmd|\.ps1|\.cjs|\.sh)?|feedstock-connector-tray(?:\.cmd|\.ps1)?|node\.exe|(?:server|cli)\.js)$")),
]

# 文本禁止项：不得出现安装目录/连接器配置/PAT 路径/旧命令/检索技能/连接器运行时内容。
FORBIDDEN_TEXT = [
    ("检索技能引用", re.compile(r"feedstock-retrieval")),
    ("未知 feedstock 技能/资源引用", re.compile(r"feedstock-(?!data-governance\b|connector\b)[a-z][a-z0-9-]*")),
    ("旧技能安装路径", re.compile(r"skills[/\\]feedstock")),
    ("连接器控制/配置/环境文件引用", re.compile(r"\bconnector\.(?:sh|cmd|ps1|json|env)\b")),
    ("安装环境/信息文件引用", re.compile(r"(?<![A-Za-z0-9_])install\.env\b|install-info\.txt")),
    ("PAT 路径引用", re.compile(r"\bpat\.txt\b|data[/\\]secrets")),
    ("通过技能路径定位安装目录", re.compile(r"readlink\s+-f|SKILL_REAL|CONNECTOR_HOME|CONNECTOR_CONFIG|PAT_FILE")),
    ("安装目录/默认目录引用", re.compile(r"\.local/share/feedstock-connector|LOCALAPPDATA[^\n]{0,60}feedstock-connector|连接器安装目录|安装目录", re.IGNORECASE)),
    ("旧连接器启动/配置命令", re.compile(r"feedstock-connector\s+serve\b|(?<![A-Za-z0-9_-])--config(?![A-Za-z0-9_-])")),
    ("旧统一入口运维/业务命令", re.compile(r"feedstock-connector\s+(?:status|start|stop|restart|setup|logs|uninstall|ingest|download)\b")),
    ("运维状态字段引用", re.compile(r"\bstatus --json\b|\bprocess_state\b|\bonline=true\b")),
    ("PAT 命令行/赋值用法", re.compile(r"PAT\s*=|--pat(?:-file)?\b")),
    ("连接器运行时/控制入口引用", re.compile(r"connector-control|feedstock-connector-tray|WindowsApps|\b(?:server|cli)\.js\b|\bnode\.exe\b|\.cjs\b")),
]

# 真实凭据形态（不是辅助脚本里的检测正则文本）。
SECRET_SHAPES = [
    ("PAT 形态", re.compile(r"fspat_[A-Za-z0-9_-]{12,}")),
    ("连接器凭据形态", re.compile(r"fsc_[A-Za-z0-9_-]{12,}")),
    ("私钥 PEM", re.compile(r"-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----")),
    ("云访问密钥形态", re.compile(r"\b(?:AKIA|ASIA)[0-9A-Z]{16}\b")),
    ("GitHub token 形态", re.compile(r"\bgh[pousr]_[A-Za-z0-9]{20,}\b")),
    ("长 Bearer token 形态", re.compile(r"Authorization:\s*Bearer\s+[A-Za-z0-9._~+/=-]{24,}")),
]

HOST_PATHS = [
    ("用户主目录", re.compile(r"/home/[A-Za-z0-9._-]+")),
    ("macOS 用户目录", re.compile(r"/Users/[A-Za-z0-9._-]+")),
    ("root 目录", re.compile(r"/root/")),
    ("挂载目录", re.compile(r"/mnt/[A-Za-z0-9._-]+")),
    ("临时目录", re.compile(r"(?<![A-Za-z0-9_])/(?:tmp|var/tmp)/")),
    ("Windows 用户目录", re.compile(r"[A-Za-z]:[/\\]Users[/\\]", re.IGNORECASE)),
    ("仓库绝对路径", re.compile(re.escape(str(ROOT)))),
]

REQUIRED_CONTENT = {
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
}

# 三处校验分工与最小收敛：
# - scripts/package-skills.sh 的 content_checks 是打包期必需内容；
# - .agents/skills/feedstock-data-governance/tests/run-tests.py 的 CLI_ONLY_REQUIRED 是源侧固定用例；
# - 本测试独立复核最终压缩包，并断言上述两处的必需词都被本测试覆盖，避免规则漂移。
CONVERGENCE_ERRORS: list[str] = []

errors: list[str] = []


def err(message: str) -> None:
    errors.append(message)


with zipfile.ZipFile(ARCHIVE) as zf:
    bad = zf.testzip()
    if bad is not None:
        err(f"压缩包 CRC 校验失败: {bad}")
    names = [info.filename for info in zf.infolist()]
    if f"{SKILL}/SKILL.md" not in names:
        err("缺少顶层 SKILL.md")

    tops = {name.split("/", 1)[0] for name in names if name.strip("/")}
    if tops != {SKILL}:
        err(f"压缩包顶层应只有 {SKILL}/，实际: {sorted(tops)}")

    files = sorted(info.filename for info in zf.infolist() if not info.is_dir())
    if files != sorted(f"{SKILL}/{item}" for item in EXPECTED_FILES):
        err("包内文件清单与预期不一致：\n" + "\n".join(f"  实际: {name}" for name in files))

    for name in names:
        for label, pattern in FORBIDDEN_PATHS:
            if pattern.search(name):
                err(f"包内路径命中禁止项【{label}】: {name}")

    if EXTRACT.exists():
        import shutil

        shutil.rmtree(EXTRACT)
    zf.extractall(EXTRACT)

skill_root = EXTRACT / SKILL
texts: dict[str, str] = {}
for path in sorted(skill_root.rglob("*")):
    if not path.is_file():
        continue
    rel_path = path.relative_to(skill_root).as_posix()
    text = path.read_text(encoding="utf-8", errors="replace")
    texts[rel_path] = text
    for label, pattern in FORBIDDEN_TEXT + SECRET_SHAPES + HOST_PATHS:
        if pattern.search(text):
            err(f"{rel_path}: 命中禁止项【{label}】")
    for label, pattern in FORBIDDEN_TEXT:
        if pattern.search(path.name):
            err(f"文件名命中禁止项【{label}】: {rel_path}")

for rel_path, required in REQUIRED_CONTENT.items():
    text = texts.get(rel_path, "")
    if not text:
        err(f"包内缺少必需文件: {rel_path}")
        continue
    missing = [term for term in required if term not in text]
    if missing:
        err(f"{rel_path} 缺少 CLI-only 预期内容: {missing}")

# frontmatter 与行数预算
skill_md = texts.get("SKILL.md", "")
lines = skill_md.splitlines()
if not lines or lines[0].strip() != "---":
    err("SKILL.md 缺少 frontmatter 起始 ---")
else:
    end = next((i for i in range(1, len(lines)) if lines[i].strip() == "---"), None)
    if end is None:
        err("SKILL.md 缺少 frontmatter 结束 ---")
    else:
        fm = {}
        for line in lines[1:end]:
            if not line.strip() or line.lstrip().startswith("#"):
                continue
            if ":" in line and not line[0].isspace():
                key, value = line.split(":", 1)
                fm[key.strip()] = value.strip().strip('"').strip("'")
        if fm.get("name") != SKILL:
            err(f"SKILL.md frontmatter name 应为 {SKILL!r}，实际 {fm.get('name')!r}")
        description = fm.get("description", "")
        if not description:
            err("SKILL.md frontmatter 缺少 description")
        if len(description) > 1024:
            err(f"SKILL.md description 过长: {len(description)}")
        if "feedstock-retrieval" in description:
            err("SKILL.md description 仍引用检索技能")
        for term in ("描述符", "快照", "接入", "治理"):
            if term not in description:
                err(f"SKILL.md description 缺少触发分支关键词: {term}")
if len(lines) > 260:
    err(f"SKILL.md 共 {len(lines)} 行，超过预算 260 行")
if "## " not in "\n".join(lines[1:]):
    err("SKILL.md 缺少工作流/资源分节")

# schema 副本与仓库一致
source_schema = ROOT / "spec/schemas/ingest-request.json"
packed_schema = skill_root / "references/ingest-request.schema.json"
if not packed_schema.is_file() or packed_schema.read_bytes() != source_schema.read_bytes():
    err("包内 ingest-request schema 与仓库 spec/schemas/ingest-request.json 不一致")

# 三处必需词收敛检查（打包配置与源侧固定用例不得出现本测试未覆盖的必需词）。
package_skills_source = (ROOT / "scripts/package-skills.sh").read_text(encoding="utf-8")
checks_match = re.search(r'"content_checks":\s*\{(.*?)\n {8}\},', package_skills_source, re.S)
if not checks_match:
    CONVERGENCE_ERRORS.append("无法解析 scripts/package-skills.sh 的 content_checks")
else:
    checks_block = checks_match.group(1)
    for rel_path in REQUIRED_CONTENT:
        item_match = re.search(r'"%s":\s*\[(.*?)\]' % re.escape(rel_path), checks_block, re.S)
        if not item_match:
            continue
        required_by_packager = set(re.findall(r'"([^"]+)"', item_match.group(1)))
        uncovered = sorted(required_by_packager - set(REQUIRED_CONTENT[rel_path]))
        if uncovered:
            CONVERGENCE_ERRORS.append(f"scripts/package-skills.sh 对 {rel_path} 的必需内容未在本测试覆盖: {uncovered}")

run_tests_source = (ROOT / ".agents/skills/feedstock-data-governance/tests/run-tests.py").read_text(encoding="utf-8")
try:
    run_tests_tree = ast.parse(run_tests_source)
    cli_only_required = None
    for node in run_tests_tree.body:
        if isinstance(node, ast.Assign) and any(isinstance(target, ast.Name) and target.id == "CLI_ONLY_REQUIRED" for target in node.targets):
            cli_only_required = ast.literal_eval(node.value)
            break
    if not isinstance(cli_only_required, dict):
        CONVERGENCE_ERRORS.append("无法解析 run-tests.py 的 CLI_ONLY_REQUIRED")
    else:
        for rel_path, terms in cli_only_required.items():
            if rel_path not in REQUIRED_CONTENT:
                CONVERGENCE_ERRORS.append(f"run-tests.py 的 CLI_ONLY_REQUIRED 含本测试未覆盖的文件: {rel_path}")
                continue
            uncovered = sorted(set(terms) - set(REQUIRED_CONTENT[rel_path]))
            if uncovered:
                CONVERGENCE_ERRORS.append(f"run-tests.py 对 {rel_path} 的必需内容未在本测试覆盖: {uncovered}")
except SyntaxError as exc:
    CONVERGENCE_ERRORS.append(f"无法解析 run-tests.py: {exc}")

if errors:
    print("[FAIL] SKILL 包校验失败：", file=sys.stderr)
    for item in errors:
        print(f"  - {item}", file=sys.stderr)
    sys.exit(1)

if CONVERGENCE_ERRORS:
    print("[FAIL] 三处 SKILL 必需词校验不一致：", file=sys.stderr)
    for item in CONVERGENCE_ERRORS:
        print(f"  - {item}", file=sys.stderr)
    sys.exit(1)

print(f"[OK] 包清单/禁止模式/CLI-only 内容/frontmatter/三处必需词收敛校验通过（{len(texts)} 个文件，SKILL.md {len(lines)} 行）")
PY
ok "压缩包内容校验通过"

echo "== 运行包内校验脚本示例 =="
PKG_SKILL="$EXTRACT/feedstock-data-governance"
[ -d "$PKG_SKILL" ] || fail "解压目录缺少 $PKG_SKILL"
EXAMPLE_OUT="$WORK/example-helper.log"
if ! (cd "$PKG_SKILL" && python3 scripts/check_ingest_request.py assets/ingest-request.example.json) >"$EXAMPLE_OUT" 2>&1; then
  cat "$EXAMPLE_OUT" >&2
  fail "包内校验脚本对示例失败"
fi
grep -q '\[OK\]' "$EXAMPLE_OUT" || { cat "$EXAMPLE_OUT" >&2; fail "包内校验脚本未输出 [OK]"; }
ok "包内校验脚本对示例返回 [OK]"

echo "== 运行 SKILL 固定用例 =="
SKILL_TESTS_LOG="$WORK/skill-tests.log"
if ! python3 "$ROOT/.agents/skills/feedstock-data-governance/tests/run-tests.py" \
  --schema "$ROOT/spec/schemas/ingest-request.json" >"$SKILL_TESTS_LOG" 2>&1; then
  cat "$SKILL_TESTS_LOG" >&2
  fail "SKILL 固定用例失败"
fi
tail -n 1 "$SKILL_TESTS_LOG"
ok "SKILL 固定用例通过"

echo "== 校验源码引用清理 =="
skill_dirs="$(find "$ROOT/.agents/skills" -mindepth 1 -maxdepth 1 -type d -printf '%f\n' | sort)"
if [ "$skill_dirs" != "feedstock-data-governance" ]; then
  fail ".agents/skills 应只保留 feedstock-data-governance，实际为: $(echo "$skill_dirs" | tr '\n' ' ')"
fi
if grep -qi 'retrieval' "$ROOT/scripts/package-skills.sh"; then
  fail "scripts/package-skills.sh 仍引用检索技能"
fi
if grep -q 'spec/mcp' "$ROOT/scripts/package-skills.sh"; then
  fail "scripts/package-skills.sh 仍引用 spec/mcp"
fi
if grep -rqi 'retrieval' "$ROOT/.agents/skills" 2>/dev/null; then
  fail ".agents/skills 仍引用检索技能"
fi
ok "检索技能目录与源码引用已清理"

echo "== 验证 --format tar.gz 只产出治理归档 =="
OUT_TGZ="$WORK/out-tgz"
LOG_TGZ="$WORK/package-tgz.log"
mkdir -p "$OUT_TGZ"
if ! bash "$ROOT/scripts/package-skills.sh" --format tar.gz --out-dir "$OUT_TGZ" >"$LOG_TGZ" 2>&1; then
  cat "$LOG_TGZ" >&2
  fail "package-skills.sh --format tar.gz 失败"
fi
entries="$(find "$OUT_TGZ" -mindepth 1 -maxdepth 1 -printf '%f\n' | sort)"
if [ "$entries" != "feedstock-data-governance-${SKILL_RELEASE}.tar.gz" ]; then
  fail "--format tar.gz 输出目录应只保留 feedstock-data-governance-${SKILL_RELEASE}.tar.gz，实际为: $(echo "$entries" | tr '\n' ' ')"
fi
ok "--format tar.gz 也只产出治理归档"

echo
echo "[OK] SKILL 包独立交付校验全部通过"
