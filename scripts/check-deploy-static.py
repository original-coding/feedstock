#!/usr/bin/env python3
"""部署/安装器静态门禁（不启动 Docker、不访问网络）。

覆盖本轮暴露的两类漂移：
  1. `spec/mcp/server.json` 的下载命令与 Windows/控制入口/MCP 示例不一致；
  2. 生成的 `center.sh info` 缺少 install.env 变量加载（`set -u` 下直接失败）。

用法：
  python3 scripts/check-deploy-static.py
"""
from __future__ import annotations

import json
import re
import subprocess
import sys
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
SERVER_SPEC = ROOT / "spec" / "mcp" / "server.json"
MANIFEST = ROOT / "scripts" / "connector-container-package-files.txt"
DOWNLOAD_RE = re.compile(
    r"feedstock-connector-download --project-id <uuid> --file-id <uuid> --out <[^>\s]+>"
)


def fail(message: str) -> None:
    print(f"deploy-static: FAIL: {message}", file=sys.stderr)
    sys.exit(1)


def ok(message: str) -> None:
    print(f"  ok  {message}")


def require_contains(path: str, needle: str, label: str) -> None:
    text = (ROOT / path).read_text(encoding="utf-8")
    if needle not in text:
        fail(f"{label} 缺少 {needle!r}（{path}）")


def check_mcp_download_command() -> str:
    instructions = json.loads(SERVER_SPEC.read_text(encoding="utf-8"))["initialize_result"]["instructions"]
    match = DOWNLOAD_RE.search(instructions)
    if not match:
        fail("spec/mcp/server.json initialize_result.instructions 缺少 feedstock-connector-download 命令")
    command = match.group(0)
    if "feedstock-connector download --project-id" in instructions:
        fail("spec/mcp/server.json initialize_result.instructions 仍包含旧统一入口下载命令")
    for path in (
        "src/connector/src/mcp-contract.ts",
        "src/connector/windows/connector.ps1",
        "scripts/connector-control.sh",
        "spec/mcp/examples/initialize.result.json",
    ):
        require_contains(path, command, "下载指引")
    for path in ("tests/deploy/mcp_checks.py", "tests/deploy/run_deploy_verification.py"):
        text = (ROOT / path).read_text(encoding="utf-8")
        if "feedstock-connector download --project-id" in text:
            fail(f"{path} 仍硬编码旧下载命令；应从 spec 派生")
    ok("MCP 下载命令与 spec/模板/部署断言一致")
    return command


def check_package_manifest() -> None:
    lines = [
        line.strip()
        for line in MANIFEST.read_text(encoding="utf-8").splitlines()
        if line.strip() and not line.lstrip().startswith("#")
    ]
    if len(lines) != len(set(lines)):
        fail(f"{MANIFEST.relative_to(ROOT)} 有重复条目")
    for required in ("feedstock-connector-download", "feedstock-connector-ingest", "install-connector.sh"):
        if required not in lines:
            fail(f"{MANIFEST.relative_to(ROOT)} 缺少 {required}")
    for path in ("scripts/package-connector-container.sh", "tests/deploy/run_offline_package_verification.py"):
        require_contains(path, "connector-container-package-files.txt", "共享包清单")
    ok("容器包文件清单共享且包含两个 agent 工具")


def check_bash_compatibility() -> None:
    for path in sorted((ROOT / "scripts").glob("*.sh")):
        text = path.read_text(encoding="utf-8", errors="replace")
        if re.search(r"(?m)^\s*(?:local|declare)\s+-n\b", text):
            fail(f"{path.relative_to(ROOT)} 使用了 Bash 4.3+ nameref（local -n/declare -n）")
    ok("部署脚本未使用 Bash 4.3+ nameref")


def check_center_offline_db_image() -> None:
    require_contains("scripts/package-center-offline.sh", "images/db.tar", "中心离线包数据库镜像")
    require_contains("scripts/package-center-offline.sh", "IMAGE_DB_NAME", "中心离线包数据库镜像清单")
    require_contains("scripts/package-center-offline.sh", "feedstock-postgres:pg16", "中心数据库镜像稳定标签")
    require_contains("scripts/install-center.sh", "OFFLINE_DB_FILE", "中心安装器数据库离线镜像")
    require_contains("scripts/install-center.sh", "IMAGE_DB_NAME", "中心安装器数据库离线镜像清单")
    require_contains("scripts/install-center.sh", "feedstock-postgres:pg16", "中心安装器数据库镜像稳定标签")
    compose = (ROOT / "docker" / "compose.yaml").read_text(encoding="utf-8")
    match = re.search(r"(?ms)^  db:\n(.*?)(?=^  [A-Za-z0-9_-]+:)", compose)
    if not match:
        fail("docker/compose.yaml 找不到 db 服务")
    if re.search(r"(?m)^\s+ports:\s*$", match.group(1)):
        fail("docker/compose.yaml 的 db 服务不应发布宿主机端口")
    ok("中心数据库镜像已纳入离线包且 db 不发布宿主机端口")


def check_center_script_info() -> None:
    installer = (ROOT / "scripts" / "install-center.sh").read_text(encoding="utf-8")
    marker = "cat >\"$TARGET/center.sh\" <<'CENTER_SH_EOF'\n"
    start = installer.find(marker)
    if start < 0:
        fail("scripts/install-center.sh 找不到 center.sh heredoc 起点")
    start += len(marker)
    end = installer.find("\nCENTER_SH_EOF\n", start)
    if end < 0:
        fail("scripts/install-center.sh 找不到 center.sh heredoc 终点")
    script = installer[start:end] + "\n"

    with tempfile.TemporaryDirectory(prefix="center-static-", dir=ROOT / "tmp") as tmp:
        install_dir = Path(tmp) / "install"
        app_dir = install_dir / "app"
        docker_dir = app_dir / "docker"
        docker_dir.mkdir(parents=True)
        for name in ("compose.yaml", "compose.host-data.yaml", "compose.connector-ca.yaml",
                     "compose.ca-only.generated.yaml"):
            (docker_dir / name).write_text("# static check\n", encoding="utf-8")
        (install_dir / "center.env").write_text("ADMIN_USERNAME=admin\n", encoding="utf-8")
        (install_dir / "install.env").write_text(
            "\n".join(
                [
                    "INSTALL_FORMAT=1",
                    f"PROJECT_NAME={install_dir.name}-center",
                    f"COMPOSE_NETWORK={install_dir.name}-center",
                    f"CENTER_PORT=9443",
                    f"ACCESS_HOST=localhost",
                    "ACCESS_HOST_KIND=dns",
                    f"WEB_ORIGIN=https://localhost:9443",
                    f"DATA_DIR={install_dir / 'data'}",
                    f"CENTER_DATA_DIR={install_dir / 'data' / 'center'}",
                    f"CENTER_POSTGRES_DATA_DIR={install_dir / 'data' / 'postgres'}",
                    "TLS_MODE=self-signed",
                    "ISSUANCE_ENABLED=1",
                    "CA_FINGERPRINT=0123456789abcdef",
                    "CA_TRUST_STORE=",
                    "CA_TRUST_STATE=skipped",
                    "SOURCE_VERSION=0.1.0-staticcheck",
                    "SOURCE_APP_VERSION=0.1.0",
                    "SOURCE_COMMIT=staticcheckcommit",
                    "CENTER_EXTRA_SAN_IPS=10.10.0.5",
                    "IMAGE_SOURCE=local",
                    "",
                ]
            ),
            encoding="utf-8",
        )
        center_sh = install_dir / "center.sh"
        center_sh.write_text(script, encoding="utf-8")
        result = subprocess.run(
            ["bash", str(center_sh), "info"],
            capture_output=True,
            text=True,
            timeout=20,
            cwd=ROOT,
        )
        output = (result.stdout or "") + (result.stderr or "")
        if result.returncode != 0:
            fail(f"生成的 center.sh info 退出码 {result.returncode}: {output.strip()[:500]}")
        for token in ("0.1.0", "staticcheckcommit", "10.10.0.5", "已启用"):
            if token not in output:
                fail(f"center.sh info 输出缺少 {token!r}")
    ok("生成的 center.sh info 可读取版本/额外 SAN 并正常输出")


def main() -> int:
    check_mcp_download_command()
    check_package_manifest()
    check_bash_compatibility()
    check_center_offline_db_image()
    check_center_script_info()
    print("deploy-static: OK")
    return 0


if __name__ == "__main__":
    sys.exit(main())
