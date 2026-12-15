#!/usr/bin/env python3
"""敏感日志扫描：只输出命中类别/数量，绝不打印秘密本身。

扫描对象：
  - `docker compose logs --no-color`（center / embedding / db 的全部日志）；
  - 连接器日志文件（tmp/e2e/connector.log）；
  - 可选额外日志文件（如 tmp/dev-up.log）。
扫描内容：
  - 已知秘密字面量（来自 tmp/e2e/scan-secrets.json：密码、PAT、连接器凭据、ticket、
    access/refresh token、原文标记、JWT_SECRET）；
  - token 前缀模式（fspat_ / fsc_ / fst_）兜底检查。

输出：仅类别与命中数量；命中任何一类时退出码非 0。不写任何秘密明文。
"""
from __future__ import annotations

import argparse
import json
import os
import re
import subprocess
import sys

ROOT = os.path.abspath(os.path.join(os.path.dirname(__file__), "..", ".."))

# token 前缀兜底模式（已知秘密字面量之外的第二道检查）。
TOKEN_PATTERNS = {
    "pattern:fspat": re.compile(r"fspat_[A-Za-z0-9_-]{16,}"),
    "pattern:fsc": re.compile(r"fsc_[A-Za-z0-9_-]{16,}"),
    "pattern:fst": re.compile(r"fst_[A-Za-z0-9_-]{16,}"),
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


def load_secrets(path: str) -> dict[str, list[str]]:
    with open(path, "r", encoding="utf-8") as f:
        raw = json.load(f)
    out: dict[str, list[str]] = {}
    for key, values in raw.items():
        vals = values if isinstance(values, list) else [values]
        # 只扫描长度 >= 6 的字符串，避免用户名等非秘密短串误报。
        out[key] = sorted({str(v) for v in vals if isinstance(v, str) and len(v) >= 6})
    return out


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

    secrets = load_secrets(args.secrets)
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
    print(f"  扫描来源: {', '.join(n for n, _ in sources)}；已知秘密类别 {len(secrets)} 类。")
    if total:
        for line in format_report(total):
            print(line)
        for name, c in per_source.items():
            if c:
                print(f"  来源 {name}: " + ", ".join(f"{k}={v}" for k, v in sorted(c.items())))
    else:
        print("  [OK] 未命中任何已知秘密字面量或 token 前缀模式。")

    if args.json_out:
        os.makedirs(os.path.dirname(args.json_out), exist_ok=True)
        with open(args.json_out, "w", encoding="utf-8") as f:
            json.dump(
                {
                    "sources": [n for n, _ in sources],
                    "counts": total,
                    "per_source": per_source,
                    "categories_scanned": sorted(secrets.keys()),
                    "passed": not total,
                },
                f,
                ensure_ascii=False,
                indent=2,
            )

    return 0 if not total else 1


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
