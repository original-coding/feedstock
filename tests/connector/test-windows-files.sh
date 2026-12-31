#!/usr/bin/env bash
# Windows 连接器包资产静态测试（Linux 上执行；不运行 Windows 原生行为）。
#
# 覆盖：src/connector/windows 下的薄转发入口/控制入口/安装器/卸载器/托盘脚本与 README/config：
#   - 必需文件；.cmd ASCII+CRLF；含中文 .ps1 UTF-8 BOM+CRLF；无裸 LF/C0 控制字符；括号/花括号平衡；
#   - 转发链与 marker（connector.cmd/.ps1 → app\bin\feedstock-connector.exe + 控制入口 env；
#     feedstock-connector.cmd/.ps1 → bin\feedstock-connector.exe；CLI .cmd/.ps1 → feedstock-connector-cli.exe；
#     托盘/安装/卸载入口）；
#   - 安装器：bootstrap setup 参数、宿主 ca trust、CLI helper exe/agent CLI（feedstock-connector-agent.exe）/
#     PATH/指针/快捷方式/注册项、端口参数、旧 Node 进程匹配、旧版 agent 工具残留清理与卸载入口；
#     卸载器：确认/-Yes/-PurgeData/临时副本/helper 与 agent CLI 兜底、旧版 agent 工具清理；
#   - 托盘：WinForms 菜单、Go 二进制 serve、connector.pid、mcp config --client、单实例；
#   - 去 Node 运行期/源码：薄入口不含 Node 引用，整体无 runtime/node、dist、cjs、package.json、npm 等；
#   - 无秘密/构建机路径；README 最小包说明（两二进制/agent CLI/MCP 接入指南与工作根）；config.example 字段完整；
#   - 若已有构建好的 Windows zip，额外校验 19 文件/两 exe 归档条目与禁止项。
#
# 用法：bash tests/connector/test-windows-files.sh
set -u -o pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd -P)"

python3 - "$ROOT" <<'PY'
from __future__ import annotations

import json
import re
import sys
import zipfile
from pathlib import Path

root = Path(sys.argv[1])
win = root / "src" / "connector" / "windows"
passed = 0
failed = 0


def ok(msg: str) -> None:
    global passed
    passed += 1
    print(f"  ok  {msg}")


def fail(msg: str) -> None:
    global failed
    failed += 1
    print(f"FAIL  {msg}", file=sys.stderr)


def check(cond: bool, msg: str) -> None:
    (ok if cond else fail)(msg)


def read(name: str) -> str:
    data = (win / name).read_bytes()
    return data.decode("utf-8-sig")


CMD_FILES = [
    "connector.cmd", "feedstock-connector.cmd", "feedstock-connector-cli.cmd",
    "feedstock-connector-tray.cmd", "install-connector-windows.cmd", "uninstall-connector-windows.cmd",
]
PS1_FILES = [
    "connector.ps1", "feedstock-connector.ps1", "feedstock-connector-cli.ps1",
    "feedstock-connector-tray.ps1", "install-connector-windows.ps1", "uninstall-connector-windows.ps1",
]
ICON = "feedstock-connector.ico"

print("== 必需文件与编码 ==")
for name in CMD_FILES + PS1_FILES + [ICON]:
    check((win / name).is_file(), f"必需资产存在: {name}")

for name in CMD_FILES:
    raw = (win / name).read_bytes()
    check(all(b < 128 for b in raw), f"{name}: 纯 ASCII")
    check(b"\r\n" in raw, f"{name}: 使用 CRLF")
    check(b"\n" not in raw.replace(b"\r\n", b""), f"{name}: 无裸 LF")
    body = raw.replace(b"\r\n", b"").replace(b"\t", b"")
    check(all(b >= 0x20 for b in body), f"{name}: 无 C0 控制字符")
    text = raw.decode("ascii")
    check(text.startswith("@echo off"), f"{name}: 首行 @echo off")
    check("feedstock-connector-managed: v1" in text, f"{name}: 含项目所有权 marker")

for name in PS1_FILES:
    raw = (win / name).read_bytes()
    check(raw.startswith(b"\xef\xbb\xbf"), f"{name}: UTF-8 BOM")
    check(b"\r\n" in raw, f"{name}: 使用 CRLF")
    check(b"\n" not in raw.replace(b"\r\n", b""), f"{name}: 无裸 LF")
    try:
        text = raw.decode("utf-8-sig")
    except UnicodeDecodeError:
        fail(f"{name}: 不是有效 UTF-8")
        continue
    check(all(ord(c) >= 0x20 or c in "\r\n\t" for c in text), f"{name}: 无 C0 控制字符")
    if any(ord(c) > 127 for c in text):
        check(raw.startswith(b"\xef\xbb\xbf"), f"{name}: 含中文且带 BOM")
    if name in ("connector.ps1", "feedstock-connector-cli.ps1", "feedstock-connector-tray.ps1",
                "install-connector-windows.ps1", "uninstall-connector-windows.ps1"):
        check("feedstock-connector-managed: v1" in text, f"{name}: 含项目所有权 marker")
    # 粗略括号平衡（忽略字符串/注释）
    code = []
    i = 0
    in_s = None
    line_comment = False
    block_comment = False
    while i < len(text):
        c = text[i]
        nxt = text[i + 1] if i + 1 < len(text) else ""
        if line_comment:
            if c == "\n":
                line_comment = False
            i += 1
            continue
        if block_comment:
            if c == "#" and nxt == ">":
                block_comment = False
                i += 2
                continue
            i += 1
            continue
        if in_s:
            if c == in_s:
                if in_s == '"' and nxt == '"':
                    i += 2
                    continue
                in_s = None
            elif c == "`" and in_s == '"':
                i += 2
                continue
            i += 1
            continue
        if c == "<" and nxt == "#":
            block_comment = True
            i += 2
            continue
        if c == "#":
            line_comment = True
            i += 1
            continue
        if c in ('"', "'"):
            in_s = c
            i += 1
            continue
        code.append(c)
        i += 1
    joined = "".join(code)
    balanced = True
    for op, cl in (("{", "}"), ("(", ")")):
        bal = 0
        for ch in joined:
            if ch == op:
                bal += 1
            elif ch == cl:
                bal -= 1
                if bal < 0:
                    balanced = False
                    break
        if bal != 0:
            balanced = False
    check(balanced, f"{name}: 括号/花括号平衡")
    for bad in (r"\$pid\s*=", r"\$args\s*=", r"\$host\s*=", r"\$input\s*="):
        check(re.search(bad, joined) is None, f"{name}: 不覆盖 PowerShell 自动变量 {bad}")

ico = (win / ICON).read_bytes()
check(ico[:4] == b"\x00\x00\x01\x00", "feedstock-connector.ico: 有效 ICO 头")

print("== 转发链与入口语义 ==")
texts = {name: read(name) for name in CMD_FILES + PS1_FILES}


def contains(name: str, needles: list[str]) -> None:
    text = texts[name]
    for needle in needles:
        check(needle in text, f"{name}: 含 {needle!r}")


contains("connector.cmd", ["connector.ps1", "%*", "ERRORLEVEL", "powershell.exe", "-ExecutionPolicy Bypass"])
contains("connector.ps1", [
    "FEEDSTOCK_CONNECTOR_CONTROL_ENTRY", "FEEDSTOCK_CONNECTOR_INSTALL_DIR",
    "app\\bin\\feedstock-connector.exe", "uninstall-connector-windows.ps1",
    "--purge-data", "--yes", "$LASTEXITCODE",
])
contains("feedstock-connector.cmd", ["feedstock-connector.ps1", "%*", "ERRORLEVEL"])
contains("feedstock-connector.ps1", ["bin\\feedstock-connector.exe", "app\\bin\\feedstock-connector.exe", "$LASTEXITCODE"])
contains("feedstock-connector-cli.cmd", ["feedstock-connector-cli.ps1", "%*", "ERRORLEVEL", "powershell.exe"])
contains("feedstock-connector-cli.ps1", [
    "feedstock-connector-cli.exe", "$LASTEXITCODE", "feedstock-connector-managed: v1",
    "feedstock-connector.cmd", "uninstall",
])
contains("feedstock-connector-tray.cmd", ["feedstock-connector-tray.ps1", "powershell.exe", "-NotifyStarted"])
tray = texts["feedstock-connector-tray.ps1"]
for needle in [
    "-InstallDir", "NotifyStarted", "connector.pid", "tray.pid", "mcp config --client",
    "serve", "feedstock-connector.exe", "NotifyIcon", "ContextMenuStrip", "Stop-Connector",
    "Start-Connector", "Get-CimInstance Win32_Process", "server.js", "feedstock-connector",
    "Restart connector", "Start with Windows",
]:
    check(needle in tray, f"feedstock-connector-tray.ps1: 含 {needle!r}")

# 薄入口不得引用 Node
thin = ["connector.ps1", "connector.cmd", "feedstock-connector.ps1", "feedstock-connector.cmd",
        "feedstock-connector-cli.ps1", "feedstock-connector-cli.cmd", "feedstock-connector-tray.cmd"]
for name in thin:
    check(re.search(r"\bnode(\.exe)?\b", texts[name], re.IGNORECASE) is None, f"{name}: 薄入口不引用 Node")

print("== 安装器静态语义 ==")
installer = texts["install-connector-windows.ps1"]
for needle in [
    "-InstallDir", "-CliDir", "-ListenPort", "-McpPort", "-ForceCli", "-AutoStart", "-NoAutoStart",
    "-Start", "-Reconfigure", "-TrustSystemCa", "-NoTrustSystemCa", "NoPrompt", "Status", "SetupArgs",
    "FEEDSTOCK_CONNECTOR_BOOTSTRAP", "--no-install-system-ca", "--install-dir", "--listen-port",
    "--mcp-port", "SHA256SUMS", "RELEASE-INFO", "ca", "trust", "GLOBAL_CLI_PATH", "GLOBAL_CLI_HELPER",
    "GLOBAL_CLI_BINARY", "CLI_DIR", "PATH_ENTRY_ADDED", "CA_TRUST_STATE", "CA_TRUST_STORE",
    "INSTALLED_AT", "-PurgeData", "Uninstall", "New-Shortcut", "icacls", "GetValueKind",
    "ExpandString", "HKCU", "Win32_Process", "server.js", "node.exe", "feedstock-connector-cli.exe",
    "Test-PortAvailable", "DefaultPort", "9045", "Test-Interactive", "Read-Confirm",
    "feedstock-connector-agent.exe", "bin\\feedstock-connector-agent.exe", "feedstock-connector-agent ",
    "Remove-LegacyCliTools", "feedstock-connector-download.exe", "feedstock-connector-ingest.exe",
]:
    check(needle in installer, f"install: 含 {needle!r}")
check("$AgentName = 'feedstock-connector-agent.exe'" in installer, "install: 安装 agent CLI 为 feedstock-connector-agent.exe")
check("$AgentDownloadName" not in installer and "$AgentIngestName" not in installer, "install: 不再使用旧 agent 工具变量")
check("bin\\feedstock-connector-download.exe" not in installer and "bin\\feedstock-connector-ingest.exe" not in installer,
      "install: 不安装旧 agent 二进制（仅清理 CLI 目录旧残留）")
check("feedstock-connector-agent --work-root" in installer, "install: 摘要/提示展示 agent CLI --work-root 用法")
check("'bin\\feedstock-connector.exe', 'bin\\feedstock-connector-agent.exe'" in installer, "install: 包必需文件为两 exe")
check("$port + 1" in installer or "existingListenPort + 1" in installer, "install: MCP 端口默认按连接器端口 + 1 推导")
check("IsInputRedirected" in installer, "install: 使用 IsInputRedirected 判定交互模式")
check("--no-install-system-ca" in installer and "hostsystemtrust" in installer.lower(), "install: 宿主系统信任流程")

uninstaller = texts["uninstall-connector-windows.ps1"]
for needle in [
    "-InstallDir", "-PurgeData", "-Yes", "Test-Interactive", "Read-Confirm", "uninstall",
    "--home", "--purge-data", "--yes", "feedstock-connector-cli.exe", "GLOBAL_CLI_BINARY",
    "Stop-Existing", "node.exe", "server.js", "Win32_Process", "uninstall-connector-windows.cmd",
    "feedstock-connector-uninstall-", "Test-Path", "Remove-Item",
    "feedstock-connector-agent.exe", "Test-ManagedAgentTool",
    "feedstock-connector-download.exe", "feedstock-connector-ingest.exe",
]:
    check(needle in uninstaller, f"uninstall: 含 {needle!r}")
check("$AgentName = 'feedstock-connector-agent.exe'" in uninstaller, "uninstall: 兜底清理 agent CLI 与旧残留")
check("$AgentDownloadName" not in uninstaller and "$AgentIngestName" not in uninstaller, "uninstall: 不再使用旧 agent 工具变量")

print("== 去 Node 运行期/源码、无秘密/构建路径 ==")
for name in CMD_FILES + PS1_FILES:
    text = texts[name]
    for pattern, label in [
        (r"node_modules", "node_modules"),
        (r"package\.json|package-lock\.json|tsconfig\.json", "Node package metadata"),
        (r"dist[/\\]server\.js|dist[/\\]cli\.js|bin[/\\]feedstock-connector\.cjs", "dist/cjs runtime"),
        (r"runtime[/\\]node|runtime[/\\]bin[/\\]node", "bundled Node runtime"),
        (r"package\.mjs|verify-package|BUILD-INFO\.json", "legacy Node build"),
        (r"npm\s+(run|ci|install)", "npm invocation"),
        (r"node\s+-e\b", "node -e"),
    ]:
        check(re.search(pattern, text) is None, f"{name}: 不含 {label}")
    for pattern, label in [
        (r"-----BEGIN (?:[A-Z0-9 ]+ )?PRIVATE KEY-----", "private key"),
        (r"-----BEGIN CERTIFICATE-----", "certificate"),
        (r"fspat_[A-Za-z0-9_-]{8,}", "PAT"),
        (r"fsc_[A-Za-z0-9_-]{16,}", "connector credential"),
        (r"/home/", "build /home path"),
        (r"[A-Za-z]:\\Users\\|[A-Za-z]:\\work\\", "build Windows path"),
    ]:
        check(re.search(pattern, text) is None, f"{name}: 不含 {label}")

print("== README 与 config.example ==")
readme = (root / "src" / "connector" / "README.md").read_text(encoding="utf-8")
for needle in [
    "feedstock-connector", "feedstock-connector-agent", "--work-root",
    "feedstock_get_ingest_guide", "feedstock_get_ingest_work_root",
    "RELEASE-INFO", "SHA256SUMS", "install-connector.sh", "install-connector-windows.cmd",
    "connector.sh", "connector.cmd", "mcp config --client", "uninstall", "data/", "PAT",
]:
    check(needle in readme, f"README: 含 {needle!r}")
for old in ("feedstock-connector-download", "feedstock-connector-ingest"):
    check(old not in readme, f"README: 不引用旧 agent 工具 {old}")
for pattern, label in [
    (r"npm\s+(run|ci|install)", "npm"),
    (r"TypeScript", "TypeScript"),
    (r"dist/cli\.js|dist/server\.js", "dist JS"),
    (r"package\.json", "package.json"),
    (r"src/connector/src", "Node source path"),
]:
    check(re.search(pattern, readme) is None, f"README: 不描述 {label}")

config = json.loads((root / "src" / "connector" / "config.example.json").read_text(encoding="utf-8"))
for key in [
    "connector_id", "credential", "center_url", "ca_cert_file", "listen_host", "listen_port",
    "mcp_listen_port", "tls_cert_file", "tls_key_file", "public_fetch_origin", "external_ip",
    "extra_sans", "local_api_url", "storage_dir", "allowed_origins", "software_version",
    "heartbeat_interval_ms",
]:
    check(key in config, f"config.example.json: 含字段 {key}")
check(config.get("credential") == "fsc_replace_with_connector_credential", "config.example.json: 凭据为占位符")

print("== 若存在构建好的 Windows zip，则检查归档 ==")
info = root / "tmp" / "connector-package" / "package-info.txt"
zip_path = None
if info.is_file():
    for line in info.read_text(encoding="utf-8").splitlines():
        if line.startswith("windows_zip: "):
            candidate = Path(line.split(": ", 1)[1].strip())
            if candidate.is_file():
                zip_path = candidate
                break
if zip_path is None:
    print("  （未找到已构建 Windows zip；跳过归档检查，由 test-package-content.sh / 打包脚本覆盖）")
else:
    with zipfile.ZipFile(zip_path) as zf:
        names = zf.namelist()
        tops = {n.split("/", 1)[0] for n in names}
        check(len(tops) == 1, "zip: 唯一顶层目录")
        top = next(iter(tops))
        rels = {n[len(top) + 1:] for n in names if not n.endswith("/")}
        expected = {
            "install-connector-windows.cmd", "install-connector-windows.ps1",
            "uninstall-connector-windows.cmd", "uninstall-connector-windows.ps1",
            "feedstock-connector.cmd", "feedstock-connector.ps1",
            "connector.cmd", "connector.ps1",
            "feedstock-connector-cli.cmd", "feedstock-connector-cli.ps1",
            "feedstock-connector-tray.cmd", "feedstock-connector-tray.ps1",
            "feedstock-connector.ico",
            "bin/feedstock-connector.exe", "bin/feedstock-connector-agent.exe",
            "config.example.json", "README.md", "RELEASE-INFO", "SHA256SUMS",
        }
        check(rels == expected, f"zip: 条目集合为 19 个新包文件（缺 {sorted(expected - rels)}，多 {sorted(rels - expected)}）")
        for old in ("bin/feedstock-connector-download.exe", "bin/feedstock-connector-ingest.exe"):
            check(old not in rels, f"zip: 不含旧二进制 {old}")
        for name in names:
            rel = name[len(top) + 1:] if name.startswith(top + "/") else name
            if rel.endswith("/"):
                continue
            check(not re.search(r"(^|/)(node|node\.exe|dist|runtime|src|tests?|docs|skills|node_modules)(/|$)", rel),
                  f"zip: 不含禁止路径 {rel}")
            check(not re.search(r"\.(js|mjs|cjs|ts|tsx|log)$", rel), f"zip: 不含 JS/TS/日志 {rel}")
        for exe in ("bin/feedstock-connector.exe", "bin/feedstock-connector-agent.exe"):
            check(zf.read(top + "/" + exe)[:2] == b"MZ", f"zip: {exe} 为 PE（MZ）")

print(f"\n== 结果 ==\n通过 {passed}，失败 {failed}")
sys.exit(1 if failed else 0)
PY
