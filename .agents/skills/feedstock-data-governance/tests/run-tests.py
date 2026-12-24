#!/usr/bin/env python3
"""固定用例测试：接入请求示例符合 schema，校验脚本接受有效请求并拒绝无效请求。

用法：python3 tests/run-tests.py [--schema <ingest-request.schema.json>]

只读、离线、不调用真实中心，不读取真实凭据或业务数据。退出码：0 全部通过；1 有用例失败；2 用法或路径错误。
"""
from __future__ import annotations

import argparse
import copy
import json
import re
import subprocess
import sys
import tempfile
from pathlib import Path

TESTS_DIR = Path(__file__).resolve().parent
SKILL_DIR = TESTS_DIR.parent
EXAMPLE = SKILL_DIR / "assets" / "ingest-request.example.json"
HELPER = SKILL_DIR / "scripts" / "check_ingest_request.py"

# Agent 文档要求：只通过 PATH 中的 agent 接入/下载工具完成业务操作；不出现运维命令或运维状态字段。
CLI_ONLY_REQUIRED = {
    "SKILL.md": [
        "feedstock-connector-ingest --request",
        "command -v feedstock-connector-ingest",
        "feedstock-connector-download",
        "停止",
        "绝对路径",
        "check_ingest_request.py",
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
        "discoverability",
        "不检查连接器状态",
    ],
    "assets/README.md": ["local_disk_path", "绝对"],
}

FORBIDDEN_DOC_PATTERNS = [
    # 只允许本技能自己的名字与全局 CLI 名；其他 feedstock-* 技能/资源（含已下线的检索技能）一律拒绝。
    ("未知 feedstock 技能/资源引用", re.compile(r"feedstock-(?!data-governance\b|connector\b)[a-z][a-z0-9-]*")),
    ("旧技能安装路径", re.compile(r"skills[/\\]feedstock")),
    ("连接器控制/配置/环境文件引用", re.compile(r"\bconnector\.(?:sh|cmd|ps1|json|env)\b")),
    ("安装环境/信息文件引用", re.compile(r"(?<![A-Za-z0-9_])install\.env\b|install-info\.txt")),
    ("PAT 路径引用", re.compile(r"\bpat\.txt\b|data[/\\]secrets")),
    ("通过技能路径定位安装目录", re.compile(r"readlink\s+-f|SKILL_REAL|CONNECTOR_HOME|CONNECTOR_CONFIG|PAT_FILE")),
    ("安装目录/默认目录引用", re.compile(r"\.local/share/feedstock-connector|LOCALAPPDATA[^\n]{0,60}feedstock-connector|连接器安装目录|安装目录", re.IGNORECASE)),
    ("旧连接器启动/配置命令", re.compile(r"feedstock-connector\s+serve\b|(?<![A-Za-z0-9_-])--config(?![A-Za-z0-9_-])")),
    ("旧统一入口运维/业务命令", re.compile(r"feedstock-connector\s+(?:status|start|stop|restart|setup|logs|uninstall|ingest|download)\b")),
    ("运维状态字段或 setup 命令", re.compile(r"\bstatus --json\b|\bprocess_state\b|\bonline=true\b|\bsetup\b")),
    ("PAT 命令行/赋值用法", re.compile(r"PAT\s*=|--pat(?:-file)?\b")),
    ("连接器运行时/控制入口引用", re.compile(r"connector-control|feedstock-connector-tray|WindowsApps|\b(?:server|cli)\.js\b|\bnode\.exe\b|\.cjs\b")),
    ("PAT 形态", re.compile(r"fspat_[A-Za-z0-9_-]{12,}")),
    ("连接器凭据形态", re.compile(r"fsc_[A-Za-z0-9_-]{12,}")),
    ("私钥 PEM", re.compile(r"-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----")),
    ("本机绝对路径", re.compile(r"/home/|/Users/|/root/|/mnt/|[A-Za-z]:[/\\]Users[/\\]")),
]


def default_schema_path() -> Path:
    # .agents/skills/feedstock-data-governance/tests -> 仓库根
    return SKILL_DIR.parents[2] / "spec" / "schemas" / "ingest-request.json"


def _type_matches(value, expected: str) -> bool:
    if expected == "object":
        return isinstance(value, dict)
    if expected == "array":
        return isinstance(value, list)
    if expected == "string":
        return isinstance(value, str)
    if expected == "integer":
        return isinstance(value, int) and not isinstance(value, bool)
    if expected == "number":
        return isinstance(value, (int, float)) and not isinstance(value, bool)
    if expected == "boolean":
        return isinstance(value, bool)
    if expected == "null":
        return value is None
    return True


def validate_shape(instance, schema, path: str = "$") -> list[str]:
    """按 ingest-request schema 使用的 JSON Schema 2020-12 子集校验，返回问题列表。"""
    errors: list[str] = []

    def add(message: str) -> None:
        errors.append(f"{path}: {message}")

    expected_type = schema.get("type")
    if expected_type is not None:
        types = expected_type if isinstance(expected_type, list) else [expected_type]
        if not any(_type_matches(instance, item) for item in types):
            add(f"类型应为 {expected_type}")
            return errors

    if "const" in schema and instance != schema["const"]:
        add(f"应等于 {schema['const']!r}")
    if "enum" in schema and instance not in schema["enum"]:
        add(f"应为 {schema['enum']} 之一")

    if isinstance(instance, dict):
        for required in schema.get("required", []):
            if required not in instance:
                add(f"缺少必填字段 {required!r}")
        properties = schema.get("properties", {})
        additional = schema.get("additionalProperties", True)
        for key, value in instance.items():
            if key in properties:
                errors.extend(validate_shape(value, properties[key], f"{path}.{key}"))
            elif additional is False:
                add(f"未知字段 {key!r}")
            elif isinstance(additional, dict):
                errors.extend(validate_shape(value, additional, f"{path}.{key}"))

    if isinstance(instance, list):
        if "minItems" in schema and len(instance) < schema["minItems"]:
            add(f"元素个数应不少于 {schema['minItems']}")
        if "maxItems" in schema and len(instance) > schema["maxItems"]:
            add(f"元素个数应不多于 {schema['maxItems']}")
        if "items" in schema:
            for index, item in enumerate(instance):
                errors.extend(validate_shape(item, schema["items"], f"{path}[{index}]"))

    if isinstance(instance, str):
        length = len(instance)
        if "minLength" in schema and length < schema["minLength"]:
            add(f"长度应不少于 {schema['minLength']} 码点")
        if "maxLength" in schema and length > schema["maxLength"]:
            add(f"长度应不多于 {schema['maxLength']} 码点")
        if "pattern" in schema and re.search(schema["pattern"], instance) is None:
            add(f"不匹配模式 {schema['pattern']!r}")

    return errors


def run_helper(request_path: Path | str, cwd: Path = SKILL_DIR) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        [sys.executable, str(HELPER), str(request_path)],
        cwd=str(cwd),
        text=True,
        capture_output=True,
    )


class Suite:
    def __init__(self) -> None:
        self.passed = 0
        self.failed = 0

    def check(self, name: str, condition: bool, detail: str = "") -> None:
        if condition:
            self.passed += 1
            print(f"[PASS] {name}")
        else:
            self.failed += 1
            print(f"[FAIL] {name}" + (f"：{detail}" if detail else ""))

    def test(self, name: str, fn) -> None:
        try:
            fn()
        except Exception as exc:  # noqa: BLE001 - 固定用例需要把异常转成可读失败
            self.failed += 1
            print(f"[FAIL] {name}：未预期异常 {type(exc).__name__}: {exc}")


def load_example() -> dict:
    return json.loads(EXAMPLE.read_text(encoding="utf-8"))


def test_example_shape(suite: Suite, schema: dict) -> None:
    example = load_example()
    errors = validate_shape(example, schema)
    suite.check(
        "示例请求符合 spec/schemas/ingest-request.json 形状（内置 2020-12 子集校验器）",
        not errors,
        "; ".join(errors[:5]),
    )

    try:
        import warnings

        import jsonschema

        with warnings.catch_warnings():
            warnings.simplefilter("ignore")
            validator_cls = jsonschema.validators.validator_for(schema)
            validator_cls.check_schema(schema)
            validator_cls(schema).validate(example)
        suite.check("示例请求通过 jsonschema 交叉校验", True)
    except ImportError:
        print("[INFO] 未安装 jsonschema，跳过交叉校验；内置校验器已执行")
    except Exception as exc:  # noqa: BLE001
        suite.check("示例请求通过 jsonschema 交叉校验", False, f"{type(exc).__name__}: {exc}")

    raw = EXAMPLE.read_text(encoding="utf-8")
    suite.check("示例请求不含真实凭据形态", not re.search(r"fspat_[A-Za-z0-9_-]{12,}|fsc_[A-Za-z0-9_-]{12,}", raw))
    suite.check("示例请求不含本机绝对路径", not re.search(r"/home/|/Users/|[A-Za-z]:\\\\Users\\\\", raw))


def test_example_passes_helper(suite: Suite) -> None:
    result = run_helper("assets/ingest-request.example.json")
    combined = result.stdout + result.stderr
    suite.check("校验脚本对固定示例返回退出码 0", result.returncode == 0, f"rc={result.returncode}; {combined.strip()[:300]}")
    suite.check("校验脚本输出 [OK] 与文件数量", "[OK]" in result.stdout and "2 个文件" in result.stdout, combined.strip()[:300])
    suite.check("校验脚本不输出示例外的无关内容", result.stderr.strip() == "", result.stderr.strip()[:300])


def test_classification_optional(suite: Suite) -> None:
    request = load_example()
    del request["files"][1]["classification"]
    with tempfile.TemporaryDirectory(prefix="feedstock-skill-test-") as tmp:
        path = Path(tmp) / "request.json"
        path.write_text(json.dumps(request, ensure_ascii=False), encoding="utf-8")
        result = run_helper(path)
    combined = result.stdout + result.stderr
    suite.check("省略 classification 的请求通过并提示默认/沿用规则", result.returncode == 0 and "classification" in result.stdout, combined.strip()[:300])


def test_invalid_cases(suite: Suite) -> None:
    def set_unknown_top(req: dict) -> None:
        req["rrf_k"] = 5

    def set_bad_version(req: dict) -> None:
        req["schema_version"] = "2"

    def empty_files(req: dict) -> None:
        req["files"] = []

    def duplicate_path(req: dict) -> None:
        req["files"][1]["path"] = req["files"][0]["path"]

    def absolute_path(req: dict) -> None:
        req["files"][0]["path"] = "/absolute/path.md"

    def traversal_path(req: dict) -> None:
        req["files"][0]["path"] = "../escape.md"

    def bad_classification(req: dict) -> None:
        req["files"][0]["classification"] = "L3"

    def hash_mismatch(req: dict) -> None:
        req["files"][0]["content_hash"] = "0" * 64

    def missing_local_file(req: dict) -> None:
        req["files"][0]["local_disk_path"] = "assets/example-src/面试/不存在.md"

    def credential_token(req: dict) -> None:
        req["project"]["summary"] += " " + "fspat_" + "0123456789abcdef0123"

    def slash_project_name(req: dict) -> None:
        req["project"]["name"] = "a/b"

    def dotdot_project_name(req: dict) -> None:
        req["project"]["name"] = ".."

    def too_many_tags(req: dict) -> None:
        req["project"]["tags"] = [f"tag{index}" for index in range(11)]

    def unknown_file_field(req: dict) -> None:
        req["files"][0]["discoverability"] = "public"

    def bad_hash_format(req: dict) -> None:
        req["files"][0]["content_hash"] = "ABC"

    def empty_file_summary(req: dict) -> None:
        req["files"][0]["summary"] = ""

    cases = [
        ("顶层未知字段被拒绝", set_unknown_top, ["顶层未知字段"]),
        ("schema_version 非 \"1\" 被拒绝", set_bad_version, ["schema_version"]),
        ("files 为空被拒绝", empty_files, ["非空数组"]),
        ("重复 path 被拒绝", duplicate_path, ["重复"]),
        ("绝对路径 path 被拒绝", absolute_path, ["相对 POSIX 路径"]),
        ("含 .. 段的 path 被拒绝", traversal_path, ["相对 POSIX 路径"]),
        ("L3 密级被拒绝", bad_classification, ["classification"]),
        ("hash 与本地文件不符被拒绝", hash_mismatch, ["不符"]),
        ("本地源文件缺失被拒绝", missing_local_file, ["不存在或不可读"]),
        ("描述符中的疑似凭据被拒绝", credential_token, ["凭据"]),
        ("项目名含 / 被拒绝", slash_project_name, ["project.name"]),
        ("项目名为 .. 被拒绝", dotdot_project_name, ["project.name"]),
        ("标签超过 10 个被拒绝", too_many_tags, ["最多 10"]),
        ("文件项未知字段被拒绝", unknown_file_field, ["未知字段"]),
        ("content_hash 非法格式被拒绝", bad_hash_format, ["64"]),
        ("文件摘要为空被拒绝", empty_file_summary, ["summary"]),
    ]
    with tempfile.TemporaryDirectory(prefix="feedstock-skill-test-") as tmp:
        tmpdir = Path(tmp)
        for name, mutate, expected in cases:
            request = load_example()
            mutate(request)
            path = tmpdir / "request.json"
            path.write_text(json.dumps(request, ensure_ascii=False), encoding="utf-8")
            result = run_helper(path)
            combined = result.stdout + result.stderr
            ok = result.returncode == 1 and all(part in combined for part in expected)
            suite.check(
                f"校验脚本拒绝：{name}",
                ok,
                f"rc={result.returncode}; 期望包含 {expected}; 输出={combined.strip()[:260]}",
            )


def test_usage(suite: Suite) -> None:
    no_args = subprocess.run([sys.executable, str(HELPER)], cwd=str(SKILL_DIR), text=True, capture_output=True)
    suite.check("无参数时退出码 2 并给出用法", no_args.returncode == 2 and "用法" in (no_args.stdout + no_args.stderr), f"rc={no_args.returncode}")
    help_result = subprocess.run([sys.executable, str(HELPER), "--help"], cwd=str(SKILL_DIR), text=True, capture_output=True)
    suite.check("--help 退出码 0", help_result.returncode == 0 and "用法" in help_result.stdout, f"rc={help_result.returncode}")


def test_cli_only_docs(suite: Suite) -> None:
    texts: dict[str, str] = {}
    for rel_path in CLI_ONLY_REQUIRED:
        path = SKILL_DIR / rel_path
        suite.check(f"存在 SKILL 文档: {rel_path}", path.is_file())
        if path.is_file():
            texts[rel_path] = path.read_text(encoding="utf-8")

    for rel_path, terms in CLI_ONLY_REQUIRED.items():
        missing = [term for term in terms if term not in texts.get(rel_path, "")]
        suite.check(
            f"{rel_path} 包含 CLI-only 必需内容（命令、停止提示、绝对路径建议）",
            not missing,
            f"缺少: {missing}",
        )

    for rel_path in (
        "SKILL.md",
        "references/commit-checklist.md",
        "assets/README.md",
        "scripts/check_ingest_request.py",
        "assets/ingest-request.example.json",
    ):
        path = SKILL_DIR / rel_path
        if not path.is_file():
            continue
        text = path.read_text(encoding="utf-8")
        hits = [label for label, pattern in FORBIDDEN_DOC_PATTERNS if pattern.search(text)]
        suite.check(f"{rel_path} 无禁用路径/连接器内容/旧命令", not hits, f"命中: {hits}")

    skill_dirs = sorted(
        path.name for path in SKILL_DIR.parent.iterdir() if path.is_dir() and not path.name.startswith(".")
    )
    suite.check(
        "skills 目录只保留数据治理技能（检索技能目录已删除）",
        skill_dirs == ["feedstock-data-governance"],
        f"实际目录: {skill_dirs}",
    )


def main() -> int:
    parser = argparse.ArgumentParser(description="feedstock-data-governance 固定用例测试")
    parser.add_argument("--schema", type=Path, default=default_schema_path(), help="ingest-request schema 路径")
    args = parser.parse_args()

    schema_path = args.schema.resolve()
    if not schema_path.is_file():
        print(f"[FAIL] 找不到 schema: {schema_path}", file=sys.stderr)
        return 2
    if not EXAMPLE.is_file():
        print(f"[FAIL] 找不到示例请求: {EXAMPLE}", file=sys.stderr)
        return 2
    if not HELPER.is_file():
        print(f"[FAIL] 找不到校验脚本: {HELPER}", file=sys.stderr)
        return 2

    schema = json.loads(schema_path.read_text(encoding="utf-8"))
    suite = Suite()
    print(f"schema: {schema_path}")
    print(f"skill:  {SKILL_DIR}")
    suite.test("CLI-only 文档与路径/秘密检查", lambda: test_cli_only_docs(suite))
    suite.test("示例形状与静态检查", lambda: test_example_shape(suite, schema))
    suite.test("示例通过校验脚本", lambda: test_example_passes_helper(suite))
    suite.test("classification 可选", lambda: test_classification_optional(suite))
    suite.test("无效请求用例", lambda: test_invalid_cases(suite))
    suite.test("脚本用法", lambda: test_usage(suite))

    total = suite.passed + suite.failed
    if suite.failed:
        print(f"[FAIL] 固定用例：{suite.passed}/{total} 通过，{suite.failed} 失败", file=sys.stderr)
        return 1
    print(f"[OK] 固定用例全部通过：{suite.passed}/{total}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
