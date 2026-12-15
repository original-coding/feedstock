#!/usr/bin/env python3
"""敏感日志扫描：只输出命中类别/数量，绝不打印秘密本身。

扫描对象：
  - `docker compose logs --no-color`（center / embedding / db 的全部日志）；
  - 连接器日志文件（tmp/e2e/connector.log）；
  - 可选额外日志文件（如 tmp/dev-up.log、步骤日志、.browser-tmp/out/*.log）。
秘密来源：
  - 已知秘密字面量（tmp/e2e/scan-secrets.json：密码、PAT、连接器凭据、ticket、
    access/refresh token、原文标记、JWT_SECRET）；
  - 可选额外秘密清单（--extra-secrets，JSON 格式同 scan-secrets.json）；
  - Web 阶段夹具（自动读取 `tmp/e2e/web-e2e-setup.json` 或
    `.browser-tmp/out/web-e2e-setup.json`，也可用 `--web-setup` 指定）：
    测试用户初始密码、Web 夹具文件内容（raw markers）、Web 测试连接器配置中的
    `credential`；Web 规格动态生成的合成密码（`NewPass-`/`ResetPass-`/`BlkPass-`）
    另由兜底模式覆盖。
兜底模式：
  - token 前缀（fspat_ / fsc_ / fst_）；
  - 通用 JWT 三段模式（`eyJ...`，不依赖已知字面量）；
  - Web 阶段合成密码前缀（NewPass- / ResetPass- / BlkPass-）。

输出：仅类别与命中数量；命中任何一类时退出码非 0。不写任何秘密明文。
"""
from __future__ import annotations

import argparse
import json
import os
import re
import subprocess
import sys
from collections import defaultdict

ROOT = os.path.abspath(os.path.join(os.path.dirname(__file__), "..", ".."))

# Web 阶段 setup 文件默认候选（按顺序找到即合并；不存在则跳过）。
WEB_SETUP_CANDIDATES = [
    os.path.join(ROOT, "tmp", "e2e", "web-e2e-setup.json"),
    os.path.join(ROOT, ".browser-tmp", "out", "web-e2e-setup.json"),
]

# 兜底模式（已知秘密字面量之外的第二道检查）。
# 通用 JWT 模式不依赖已知字面量：三段 base64url，头部以 eyJ（`{"` 的 base64url）开头。
TOKEN_PATTERNS = {
    "pattern:fspat": re.compile(r"fspat_[A-Za-z0-9_-]{16,}"),
    "pattern:fsc": re.compile(r"fsc_[A-Za-z0-9_-]{16,}"),
    "pattern:fst": re.compile(r"fst_[A-Za-z0-9_-]{16,}"),
    "pattern:jwt": re.compile(r"eyJ[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]{4,}"),
    "pattern:webpass": re.compile(r"(?:NewPass|ResetPass|BlkPass)-[A-Za-z0-9_-]{2,}"),
}

CATEGORY_ORDER = [
    "jwt_secret",
    "passwords",
    "pats",
    "connector_credentials",
    "tickets",
    "access_tokens",
    "refresh_tokens",
    "raw_markers",
    "pattern:fspat",
    "pattern:fsc",
    "pattern:fst",
    "pattern:jwt",
    "pattern:webpass",
]

CATEGORY_LABELS = {
    "jwt_secret": "JWT_SECRET 明文",
    "passwords": "账号密码（初始/当前/重置）",
    "pats": "PAT 明文",
    "connector_credentials": "连接器凭据明文",
    "tickets": "ticket 明文",
    "access_tokens": "access token 明文",
    "refresh_tokens": "refresh token 明文",
    "raw_markers": "原文样本标记",
    "pattern:fspat": "fspat_ 前缀模式",
    "pattern:fsc": "fsc_ 前缀模式",
    "pattern:fst": "fst_ 前缀模式",
    "pattern:jwt": "通用 JWT 三段模式（eyJ...）",
    "pattern:webpass": "Web 阶段合成密码前缀（NewPass-/ResetPass-/BlkPass-）",
}


def docker_config_env() -> dict:
    """若默认 ~/.docker 不可写，则使用仓库 tmp/docker-config（与 shell 脚本一致）。"""
    env = os.environ.copy()
    if not env.get("DOCKER_CONFIG"):
        home = os.path.expanduser("~")
        d = os.path.join(home, ".docker")
        if not os.path.isdir(d) or not os.access(d, os.W_OK):
            cfg = os.path.join(ROOT, "tmp", "docker-config")
            os.makedirs(cfg, exist_ok=True)
            env["DOCKER_CONFIG"] = cfg
    return env


def collect_compose_logs(env_file: str, compose_file: str) -> str:
    cmd = ["docker", "compose", "--env-file", env_file, "-f", compose_file, "logs", "--no-color"]
    proc = subprocess.run(cmd, cwd=ROOT, env=docker_config_env(), capture_output=True, text=True, timeout=180)
    if proc.returncode != 0:
        raise RuntimeError(f"docker compose logs 失败: {proc.stderr.strip()[:300]}")
    return proc.stdout


def normalize_secret_map(raw: dict) -> dict[str, list[str]]:
    """把 类别 -> 字符串/字符串列表 规范为长度 >= 6 的字符串列表（避免短串误报）。"""
    out: dict[str, list[str]] = {}
    for key, values in (raw or {}).items():
        vals = values if isinstance(values, list) else [values]
        out[key] = sorted({str(v) for v in vals if isinstance(v, str) and len(v) >= 6})
    return out


def load_secrets(path: str) -> dict[str, list[str]]:
    with open(path, "r", encoding="utf-8") as f:
        raw = json.load(f)
    if not isinstance(raw, dict):
        raise ValueError("秘密清单根必须是 JSON 对象（类别 -> 字符串列表）")
    return normalize_secret_map(raw)


def merge_secrets(target: dict[str, list[str]], incoming: dict[str, list[str]]) -> None:
    for cat, values in incoming.items():
        merged = set(target.get(cat, [])) | set(values)
        target[cat] = sorted(merged)


def extract_web_setup_secrets(setup: dict) -> dict[str, list[str]]:
    """从 Web E2E setup JSON 提取初始密码、夹具原文标记与测试连接器凭据（不返回 token）。"""
    raw: dict[str, set[str]] = defaultdict(set)
    run_id = setup.get("runId") if isinstance(setup.get("runId"), str) else ""

    users = setup.get("users")
    if isinstance(users, dict):
        for u in users.values():
            if not isinstance(u, dict):
                continue
            for key in ("initial_password", "password", "new_password"):
                v = u.get(key)
                if isinstance(v, str) and v:
                    raw["passwords"].add(v)

    projects = setup.get("projects")
    if isinstance(projects, dict):
        for p in projects.values():
            if not isinstance(p, dict):
                continue
            for f in p.get("files") or []:
                if not isinstance(f, dict):
                    continue
                content = f.get("content")
                if not isinstance(content, str) or not content.strip():
                    continue
                # 整段夹具内容 + 含 runId 的正文行（漏出单行也能命中）；不收录通用 markdown 标题行。
                raw["raw_markers"].add(content)
                stripped = content.strip()
                if stripped:
                    raw["raw_markers"].add(stripped)
                for line in content.splitlines():
                    line = line.strip()
                    if len(line) >= 12 and (not run_id or run_id in line):
                        raw["raw_markers"].add(line)

    connector = setup.get("connector")
    if isinstance(connector, dict):
        cfg_path = connector.get("config")
        if isinstance(cfg_path, str) and cfg_path:
            if not os.path.isabs(cfg_path):
                cfg_path = os.path.join(ROOT, cfg_path)
            if os.path.isfile(cfg_path):
                try:
                    with open(cfg_path, "r", encoding="utf-8") as f:
                        cfg = json.load(f)
                except Exception as exc:  # noqa: BLE001
                    raise ValueError(f"读取 Web 测试连接器配置失败: {type(exc).__name__}") from exc
                if isinstance(cfg, dict):
                    cred = cfg.get("credential")
                    if isinstance(cred, str) and cred:
                        raw["connector_credentials"].add(cred)

    return normalize_secret_map({k: sorted(v) for k, v in raw.items()})


def resolve_web_setup_paths(explicit: str | None) -> list[str]:
    """返回要合并的 Web setup 文件；显式指定时只认该路径，否则按默认候选自动发现。"""
    if explicit:
        return [explicit]
    return [p for p in WEB_SETUP_CANDIDATES if os.path.isfile(p)]


def scan_text(text: str, secrets: dict[str, list[str]]) -> dict[str, int]:
    """返回 类别 -> 命中次数（同一秘密多次出现按出现次数计）；不返回命中值。"""
    counts: dict[str, int] = {}
    for cat, values in secrets.items():
        n = 0
        for v in values:
            n += text.count(v)
        if n:
            counts[cat] = counts.get(cat, 0) + n
    for cat, rx in TOKEN_PATTERNS.items():
        n = len(rx.findall(text))
        if n:
            counts[cat] = counts.get(cat, 0) + n
    return counts


def merge_counts(total: dict[str, int], part: dict[str, int]) -> None:
    for k, v in part.items():
        total[k] = total.get(k, 0) + v


def format_report(counts: dict[str, int]) -> list[str]:
    lines = []
    cats = list(CATEGORY_ORDER) + sorted(k for k in counts if k not in CATEGORY_ORDER)
    for cat in cats:
        if cat in counts and counts[cat] > 0:
            label = CATEGORY_LABELS.get(cat, cat)
            lines.append(f"  [HIT] {cat}（{label}）: {counts[cat]} 处")
    return lines


def main(argv: list[str]) -> int:
    ap = argparse.ArgumentParser(description="feedstock 敏感日志扫描（只输出类别/数量）")
    ap.add_argument("--secrets", default=os.path.join(ROOT, "tmp", "e2e", "scan-secrets.json"))
    ap.add_argument("--extra-secrets", action="append", default=[], help="额外秘密清单 JSON（可重复；格式同 scan-secrets.json）")
    ap.add_argument(
        "--web-setup",
        default=None,
        help="Web E2E setup JSON（默认自动读取 tmp/e2e/web-e2e-setup.json 与 .browser-tmp/out/web-e2e-setup.json）",
    )
    ap.add_argument("--connector-log", default=os.path.join(ROOT, "tmp", "e2e", "connector.log"))
    ap.add_argument("--extra-log", action="append", default=[])
    ap.add_argument("--env-file", default=os.path.join(ROOT, "tmp", "compose.env"))
    ap.add_argument("--compose-file", default=os.path.join(ROOT, "docker", "compose.yaml"))
    ap.add_argument("--no-compose", action="store_true", help="不扫描 docker compose logs")
    ap.add_argument("--json-out", default=os.path.join(ROOT, "tmp", "e2e", "logscan.json"))
    args = ap.parse_args(argv)

    if not os.path.isfile(args.secrets):
        print(f"logscan: 未找到秘密清单 {args.secrets}（需先运行 E2E 生成）", file=sys.stderr)
        return 2

    try:
        secrets = load_secrets(args.secrets)
    except Exception as exc:  # noqa: BLE001
        print(f"logscan: 读取秘密清单失败: {type(exc).__name__}", file=sys.stderr)
        return 2
    secret_sources = ["scan_secrets"]

    for extra in args.extra_secrets:
        if not os.path.isfile(extra):
            print(f"logscan: 未找到额外秘密清单 {extra}", file=sys.stderr)
            return 2
        try:
            merge_secrets(secrets, load_secrets(extra))
        except Exception as exc:  # noqa: BLE001
            print(f"logscan: 读取额外秘密清单失败: {type(exc).__name__}", file=sys.stderr)
            return 2
        secret_sources.append("extra_secrets")

    web_setup_paths = resolve_web_setup_paths(args.web_setup)
    if args.web_setup and not os.path.isfile(args.web_setup):
        print("logscan: 未找到 --web-setup 指定的 Web setup 文件", file=sys.stderr)
        return 2
    web_loaded = 0
    for wp in web_setup_paths:
        try:
            with open(wp, "r", encoding="utf-8") as f:
                setup = json.load(f)
            if not isinstance(setup, dict):
                raise ValueError("setup 根必须是 JSON 对象")
            merge_secrets(secrets, extract_web_setup_secrets(setup))
            web_loaded += 1
        except Exception as exc:  # noqa: BLE001
            print(f"logscan: 读取 Web setup 失败（{os.path.basename(wp)}）: {type(exc).__name__}", file=sys.stderr)
            if args.web_setup:
                return 2
    if web_loaded:
        secret_sources.append("web_setup")

    sources: list[tuple[str, str]] = []

    if not args.no_compose:
        try:
            sources.append(("compose_logs", collect_compose_logs(args.env_file, args.compose_file)))
        except Exception as exc:  # noqa: BLE001
            print(f"logscan: 读取 compose 日志失败: {exc}", file=sys.stderr)
            return 2

    if os.path.isfile(args.connector_log):
        with open(args.connector_log, "r", encoding="utf-8", errors="replace") as f:
            sources.append(("connector_log", f.read()))
    else:
        print(f"logscan: 注意：连接器日志不存在 {args.connector_log}（按无内容处理）", file=sys.stderr)

    for extra in args.extra_log:
        if os.path.isfile(extra):
            with open(extra, "r", encoding="utf-8", errors="replace") as f:
                sources.append((os.path.basename(extra), f.read()))

    total: dict[str, int] = {}
    per_source: dict[str, dict[str, int]] = {}
    for name, text in sources:
        c = scan_text(text, secrets)
        per_source[name] = c
        merge_counts(total, c)

    print("敏感日志扫描结果（只显示类别/命中数，不显示内容）：")
    print(
        f"  扫描来源: {', '.join(n for n, _ in sources)}；"
        f"已知秘密字面量 {sum(len(v) for v in secrets.values())} 条（{len(secrets)} 类），兜底模式 {len(TOKEN_PATTERNS)} 类；"
        f"Web 夹具秘密来源: {'已合并' if web_loaded else '无'}（{', '.join(secret_sources)}）。"
    )
    if total:
        for line in format_report(total):
            print(line)
        for name, c in per_source.items():
            if c:
                print(f"  来源 {name}: " + ", ".join(f"{k}={v}" for k, v in sorted(c.items())))
    else:
        print("  [OK] 未命中任何已知秘密字面量、token 前缀、通用 JWT 或 Web 合成密码模式。")

    if args.json_out:
        os.makedirs(os.path.dirname(args.json_out), exist_ok=True)
        with open(args.json_out, "w", encoding="utf-8") as f:
            json.dump(
                {
                    "sources": [n for n, _ in sources],
                    "counts": total,
                    "per_source": per_source,
                    "categories_scanned": sorted(secrets.keys()),
                    "secret_counts": {k: len(v) for k, v in sorted(secrets.items())},
                    "patterns_scanned": sorted(TOKEN_PATTERNS.keys()),
                    "secret_sources": secret_sources,
                    "web_setup_loaded": web_loaded > 0,
                    "passed": not total,
                },
                f,
                ensure_ascii=False,
                indent=2,
            )

    return 0 if not total else 1


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
