#!/usr/bin/env python3
"""部署/安装器静态门禁（不启动 Docker、不访问网络）。

覆盖交付路径上的静态漂移：
  1. `spec/mcp/server.json` 的下载命令与 Go 内嵌契约/CLI/MCP 示例/部署断言一致；
  2. 连接器包（Linux 独立/容器/Windows）只含 Go 三二进制、薄入口、安装器、RELEASE-INFO 与 SHA256SUMS，
     不含 Node/旧 helper/旧 BUILD-INFO/.download-tmp 等；容器镜像运行阶段无 Node、非 root、直接二进制入口；
  3. 生成的 `center.sh info` 可读取版本/额外 SAN；
  4. 中心 Web 嵌入、最小运行镜像与离线镜像唯一安装路径。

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
    spec = json.loads(SERVER_SPEC.read_text(encoding="utf-8"))
    instructions = spec["initialize_result"]["instructions"]
    match = DOWNLOAD_RE.search(instructions)
    if not match:
        fail("spec/mcp/server.json initialize_result.instructions 缺少 feedstock-connector-download 命令")
    command = match.group(0)
    if "feedstock-connector download --project-id" in instructions:
        fail("spec/mcp/server.json initialize_result.instructions 仍包含旧统一入口下载命令")
    # Go 连接器内嵌契约副本必须与 spec 一致；说明文字/下载命令在 Go 内嵌契约与 CLI 中同步。
    embedded_spec = ROOT / "src" / "internal" / "connector" / "mcp" / "contract" / "server.json"
    if not embedded_spec.is_file():
        fail("缺少 Go 内嵌 MCP 契约副本 src/internal/connector/mcp/contract/server.json")
    if json.loads(embedded_spec.read_text(encoding="utf-8")) != spec:
        fail("src/internal/connector/mcp/contract/server.json 与 spec/mcp/server.json 不一致")
    for path in (
        "src/internal/connector/mcp/contract/server.json",
        "src/internal/connector/instance/configutil.go",
        "spec/mcp/examples/initialize.result.json",
    ):
        require_contains(path, command, "下载指引")
    for path in ("tests/deploy/mcp_checks.py", "tests/deploy/run_deploy_verification.py"):
        text = (ROOT / path).read_text(encoding="utf-8")
        if "feedstock-connector download --project-id" in text:
            fail(f"{path} 仍硬编码旧下载命令；应从 spec 派生")
    ok("MCP 下载命令与 Go 内嵌契约/CLI/MCP 示例/部署断言一致")
    return command


CONNECTOR_LINUX_FILES = {
    "install-connector.sh",
    "connector.sh",
    "feedstock-connector",
    "feedstock-connector-download",
    "feedstock-connector-ingest",
    "config.example.json",
    "README.md",
    "RELEASE-INFO",
    "SHA256SUMS",
}
CONNECTOR_CONTAINER_FILES = CONNECTOR_LINUX_FILES | {
    "docker/connector-compose.yaml",
    "images/manifest.env",
    "images/connector.tar",
}
CONNECTOR_WINDOWS_FILES = {
    "install-connector-windows.cmd", "install-connector-windows.ps1",
    "uninstall-connector-windows.cmd", "uninstall-connector-windows.ps1",
    "feedstock-connector.cmd", "feedstock-connector.ps1",
    "connector.cmd", "connector.ps1",
    "feedstock-connector-cli.cmd", "feedstock-connector-cli.ps1",
    "feedstock-connector-tray.cmd", "feedstock-connector-tray.ps1",
    "feedstock-connector.ico",
    "bin/feedstock-connector.exe",
    "bin/feedstock-connector-download.exe",
    "bin/feedstock-connector-ingest.exe",
    "config.example.json",
    "README.md",
    "RELEASE-INFO",
    "SHA256SUMS",
}


def check_package_manifest() -> None:
    lines = [
        line.strip()
        for line in MANIFEST.read_text(encoding="utf-8").splitlines()
        if line.strip() and not line.lstrip().startswith("#")
    ]
    if len(lines) != len(set(lines)):
        fail(f"{MANIFEST.relative_to(ROOT)} 有重复条目")
    actual = set(lines)
    if actual != CONNECTOR_CONTAINER_FILES:
        fail(
            f"{MANIFEST.relative_to(ROOT)} 与目标容器包清单不一致；"
            f"缺少={sorted(CONNECTOR_CONTAINER_FILES - actual)} 多余={sorted(actual - CONNECTOR_CONTAINER_FILES)}"
        )
    for path in ("scripts/package-connector-container.sh", "tests/deploy/run_offline_package_verification.py"):
        require_contains(path, "connector-container-package-files.txt", "共享包清单")
    ok("连接器容器包清单精确为 12 文件（Linux 9 + Compose + manifest + 镜像）且被打包/门禁共享")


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
    require_contains("scripts/install-center.sh", 'DB_IMAGE="$OFFLINE_DB_IMAGE"', "中心安装器固定使用清单数据库镜像")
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


def check_center_binary_delivery() -> None:
    """中心二进制交付静态门禁：Web 嵌入、最小运行镜像、离线镜像唯一安装路径。"""
    if (ROOT / "scripts" / "package-center.sh").exists():
        fail("scripts/package-center.sh 应已删除（中心只通过离线镜像包交付）")
    if (ROOT / "docker" / "center-entrypoint.sh").exists():
        fail("docker/center-entrypoint.sh 应已删除（直接以 feedstock-center 为 entrypoint）")

    offline = (ROOT / "scripts" / "package-center-offline.sh").read_text(encoding="utf-8")
    for needle, label in (
        ('git -C "$ROOT" archive --format=tar "$COMMIT"', "直接由 git archive 导出构建快照"),
        ("images/center.tar", "中心镜像"),
        ("images/embedding.tar", "embedding 镜像"),
        ("images/db.tar", "数据库镜像"),
        ("images/manifest.env", "镜像清单"),
        ("--entrypoint sh", "中心运行镜像内容校验"),
    ):
        if needle not in offline:
            fail(f"scripts/package-center-offline.sh 缺少 {label}（{needle!r}）")
    if "package-center.sh" in offline:
        fail("scripts/package-center-offline.sh 不应再调用/引用 package-center.sh")
    if "RUNTIME_IMAGE:-debian:bookworm-slim" not in offline:
        fail("scripts/package-center-offline.sh 的 RUNTIME_IMAGE 默认应为 debian:bookworm-slim")

    installer = (ROOT / "scripts" / "install-center.sh").read_text(encoding="utf-8")
    for forbidden, label in (
        ("SOURCE_MODE", "源码/git 来源模式"),
        ("git -C", "git 快照导出"),
        ("docker/center.Dockerfile", "源码构建 Dockerfile 引用"),
        ("ensure_db_image", "源码拉取数据库镜像分支"),
        ("rm -rf \"$NEW_APP/web/dist\"", "源码快照清理分支"),
    ):
        if forbidden in installer:
            fail(f"scripts/install-center.sh 不应包含 {label}（{forbidden!r}）")
    for needle, label in (
        ("images/manifest.env", "离线镜像清单校验"),
        ("load_offline_images", "离线镜像加载"),
        ("offline-images", "RELEASE-INFO pattern 校验"),
        ("# --- center trust test seam begin", "系统信任测试接缝起点"),
        ("# --- center trust test seam end", "系统信任测试接缝终点"),
    ):
        if needle not in installer:
            fail(f"scripts/install-center.sh 缺少 {label}（{needle!r}）")
    if "docker load" not in installer:
        fail("scripts/install-center.sh 缺少 docker load 离线镜像加载")
    usage_text = installer.split("usage_full()", 1)[1].split("EOF", 1)[0]
    if re.search(r"(?m)^\s*--no-build\)", installer) or "up [--no-build]" in installer or "--no-build" in usage_text:
        fail("scripts/install-center.sh 不应再接受或宣传 --no-build（仅离线镜像路径）")

    dockerfile = (ROOT / "docker" / "center.Dockerfile").read_text(encoding="utf-8")
    for needle, label in (
        ("COPY --from=web-build /build/web/dist /build/src/webdist/dist", "构建期复制 Web 产物到嵌入目录"),
        ("-tags embedweb", "embedweb 构建标签"),
        ("ARG RUNTIME_IMAGE=debian:bookworm-slim", "运行基础镜像"),
        ("ca-certificates", "CA 证书"),
        ("USER 10001:10001", "非 root 运行用户"),
        ('ENTRYPOINT ["/usr/local/bin/feedstock-center"]', "二进制直连 entrypoint"),
    ):
        if needle not in dockerfile:
            fail(f"docker/center.Dockerfile 缺少 {label}（{needle!r}）")
    runtime = dockerfile.split("# ---------- 阶段 3：", 1)
    if len(runtime) != 2:
        fail("docker/center.Dockerfile 缺少运行阶段标记")
    runtime_stage = runtime[1]
    for forbidden, label in (
        ("NODE_IMAGE", "运行阶段 Node 基础镜像参数"),
        ("/app/web/dist", "运行阶段外置 Web 目录"),
        ("center-entrypoint.sh", "入口脚本"),
        ("FROM ${NODE_IMAGE}", "Node 运行基础镜像"),
    ):
        if forbidden in runtime_stage:
            fail(f"docker/center.Dockerfile 运行阶段不应包含 {label}（{forbidden!r}）")

    compose = (ROOT / "docker" / "compose.yaml").read_text(encoding="utf-8")
    if "WEB_DIST_DIR:" in compose:
        fail("docker/compose.yaml 不应注入 WEB_DIST_DIR（生产镜像使用嵌入资源）")
    if "${RUNTIME_IMAGE:-node:20-slim}" in compose:
        fail("docker/compose.yaml 的 RUNTIME_IMAGE 默认不再使用 Node")
    for needle, label in (
        ("healthcheck:", "健康检查"),
        ("/certs/ca.crt:/certs/ca.crt:ro", "CA 只读挂载"),
        ("/certs/center.key:/certs/center.key:ro", "中心私钥只读挂载"),
    ):
        if needle not in compose:
            fail(f"docker/compose.yaml 缺少 {label}（{needle!r}）")

    # 旧引用扫描：正式交付路径不应再引用源码发布包或源码构建入口。
    old_ref = re.compile(r"package-center\.sh|tmp/center-package(?!-offline)|center-entrypoint\.sh")
    scan_roots = [ROOT / "README.md", ROOT / "AGENTS.md", ROOT / "docs", ROOT / "scripts", ROOT / "tests"]
    allowed = {ROOT / "docs" / "acceptance-record.md", ROOT / "scripts" / "check-deploy-static.py"}
    for root in scan_roots:
        files = [root] if root.is_file() else [p for p in root.rglob("*") if p.is_file()]
        for f in files:
            if f in allowed or f.suffix not in {".md", ".sh", ".py", ".yaml", ".yml", ".txt"}:
                continue
            text = f.read_text(encoding="utf-8", errors="replace")
            m = old_ref.search(text)
            if m:
                fail(f"{f.relative_to(ROOT)} 仍引用已移除的中心源码包/入口脚本: {m.group(0)!r}")
    ok("中心 Web 嵌入、最小运行镜像与离线镜像唯一安装路径静态检查通过")


def check_connector_binary_delivery() -> None:
    """连接器 Go 三二进制交付静态门禁：包脚本/镜像/薄入口/Windows 模板/无旧 Node 运行依赖。"""
    for legacy in (
        "docker/connector-entrypoint.sh",
        "scripts/connector-control.sh",
        "scripts/connector-cli.sh",
        "scripts/connector-cli-install.sh",
        "scripts/connector-ca-trust.sh",
        "scripts/build-agent-cli.sh",
        "src/connector/package.json",
        "src/connector/src",
        "src/connector/test",
        "src/connector/scripts",
    ):
        if (ROOT / legacy).exists():
            fail(f"旧 Node/shell 连接器资产应已删除: {legacy}")

    windows_assets = [
        name for name in sorted(CONNECTOR_WINDOWS_FILES)
        if name.endswith((".cmd", ".ps1", ".ico"))
    ]
    for rel in (
        "scripts/build-connector-binaries.sh",
        "scripts/package-connector.sh",
        "scripts/package-connector-container.sh",
        "scripts/check-connector-package.py",
        "scripts/connector-container-package-files.txt",
        "docker/connector.Dockerfile",
        "docker/connector-compose.yaml",
        "src/connector/connector.sh",
        "src/connector/config.example.json",
        "src/connector/README.md",
        "src/cmd/feedstock-connector/VERSION",
        *[f"src/connector/windows/{name}" for name in windows_assets],
    ):
        if not (ROOT / rel).is_file():
            fail(f"缺少连接器 Go 交付资产: {rel}")

    legacy_build_re = re.compile(
        r"package\.mjs|verify-package|BUILD-INFO|NODE_IMAGE|NPM_REGISTRY|NODE_DIST_MIRROR|"
        r"FEEDSTOCK_NODE_|node_modules|npm\s+(?:run|install|ci)|runtime/bin/node|"
        r"connector-control\.sh|connector-ca-trust\.sh|connector-cli(?:-install)?\.sh|"
        r"\.download-tmp|dist/server\.js|node\s+-e"
    )
    pkg_script = (ROOT / "scripts" / "package-connector.sh").read_text(encoding="utf-8")
    for needle in (
        "build-connector-binaries.sh", "src/cmd/feedstock-connector/VERSION",
        "RELEASE-INFO", "SHA256SUMS", "check-connector-package.py",
        "git -C \"$ROOT\" archive", "src/connector/connector.sh",
        "src/connector/README.md", "src/connector/config.example.json",
    ):
        if needle not in pkg_script:
            fail(f"scripts/package-connector.sh 缺少 {needle!r}")
    container_script = (ROOT / "scripts" / "package-connector-container.sh").read_text(encoding="utf-8")
    for needle in (
        "build-connector-binaries.sh", "connector-container-package-files.txt",
        "docker save", "images/manifest.env", "RELEASE-INFO", "SHA256SUMS",
        "check-connector-package.py", "git -C \"$ROOT\" archive",
    ):
        if needle not in container_script:
            fail(f"scripts/package-connector-container.sh 缺少 {needle!r}")
    for path in ("scripts/package-connector.sh", "scripts/package-connector-container.sh"):
        m = legacy_build_re.search((ROOT / path).read_text(encoding="utf-8"))
        if m:
            fail(f"{path} 仍引用旧 Node 打包/运行资产: {m.group(0)!r}")

    dockerfile = (ROOT / "docker" / "connector.Dockerfile").read_text(encoding="utf-8")
    for needle, label in (
        ("FROM ${BUILD_IMAGE} AS build", "Go 构建阶段"),
        ("FROM ${RUNTIME_IMAGE} AS runtime", "最小运行阶段"),
        ("go build", "Go 构建"),
        ("/out/feedstock-connector ", "主二进制构建"),
        ("/out/feedstock-connector-download", "下载工具构建"),
        ("/out/feedstock-connector-ingest", "接入工具构建"),
        ("ARG RUNTIME_IMAGE=debian:bookworm-slim", "运行基础镜像"),
        ("ca-certificates", "CA 证书"),
        ("USER 10001:10001", "非 root 运行用户"),
        ('ENTRYPOINT ["/app/bin/feedstock-connector"]', "二进制直连 entrypoint"),
        ('CMD ["serve", "--config", "/data/connector.json"]', "默认 serve 命令"),
    ):
        if needle not in dockerfile:
            fail(f"docker/connector.Dockerfile 缺少 {label}（{needle!r}）")
    runtime_parts = dockerfile.split("# ---------- 阶段 2：", 1)
    if len(runtime_parts) != 2:
        fail("docker/connector.Dockerfile 缺少运行阶段标记")
    runtime_stage = runtime_parts[1]
    if re.search(r"\bnode\b|\bnpm\b|node:|package\.json|package\.mjs|NODE_IMAGE|connector-entrypoint\.sh|/app/src|/app/dist|/app/web", runtime_stage):
        fail("docker/connector.Dockerfile 运行阶段不应包含 Node/npm/源码/外置资源")
    if re.search(r"\bnode\b|\bnpm\b|node:|package\.json|NODE_IMAGE|package\.mjs|verify-package|BUILD-INFO", dockerfile.split("# ---------- 阶段 1：", 1)[0]):
        fail("docker/connector.Dockerfile 头部注释不应残留 Node 构建参数")
    if re.search(r"package\.mjs|verify-package|BUILD-INFO|NODE_IMAGE|npm\s+(?:run|install|ci)", dockerfile):
        fail("docker/connector.Dockerfile 不应引用旧 Node 构建入口")

    compose = (ROOT / "docker" / "connector-compose.yaml").read_text(encoding="utf-8")
    for needle, label in (
        ("network_mode: host", "host 网络"),
        ('command: ["serve", "--config", "/data/connector.json"]', "serve 命令"),
        ("user:", "非 root 用户映射"),
        ("${CONNECTOR_DATA_DIR:?CONNECTOR_DATA_DIR 未设置}:/data", "仅 /data 数据挂载"),
        ("restart: unless-stopped", "重启策略"),
        ("stop_grace_period: 30s", "停止宽限"),
        ("healthcheck:", "健康检查"),
        ('test: ["CMD", "/app/bin/feedstock-connector", "health", "--config", "/data/connector.json"]', "Go health 探测"),
    ):
        if needle not in compose:
            fail(f"docker/connector-compose.yaml 缺少 {label}（{needle!r}）")
    if re.search(r"(?m)^\s+ports:", compose):
        fail("docker/connector-compose.yaml 不应发布 Compose 端口映射（host 网络）")
    if re.search(r"node\s+-e|\bnpm\b|package\.json|node:|dist/|runtime/", compose):
        fail("docker/connector-compose.yaml 不应再使用 Node 探测/运行")

    thin = (ROOT / "src" / "connector" / "connector.sh").read_text(encoding="utf-8")
    for needle, label in (
        ("FEEDSTOCK_CONNECTOR_CONTROL_ENTRY=1", "控制入口环境变量"),
        ("FEEDSTOCK_CONNECTOR_INSTALL_DIR=", "安装目录环境变量"),
        ("app/bin/feedstock-connector", "Go 主二进制路径"),
        ('exec "$BIN"', "exec 转发"),
    ):
        if needle not in thin:
            fail(f"src/connector/connector.sh 薄入口缺少 {label}（{needle!r}）")
    if len(thin.splitlines()) > 45:
        fail("src/connector/connector.sh 应为薄入口（业务逻辑在 Go 二进制）")
    if re.search(r"\.download-tmp|cmd_mcp|cmd_download|connector-control|connector-cli|node\b|package\.mjs", thin):
        fail("src/connector/connector.sh 不应包含旧 shell 实现或 Node 调用")

    # Windows 模板编码：.cmd ASCII+CRLF；.ps1 UTF-8 BOM+CRLF；含中文 .ps1 必须带 BOM。
    win_dir = ROOT / "src" / "connector" / "windows"
    for p in sorted(win_dir.glob("*.cmd")):
        data = p.read_bytes()
        if data.startswith(b"\xef\xbb\xbf"):
            fail(f"src/connector/windows/{p.name} 不应带 UTF-8 BOM")
        try:
            data.decode("ascii")
        except UnicodeDecodeError:
            fail(f"src/connector/windows/{p.name} 应为纯 ASCII")
        if b"\n" in data.replace(b"\r\n", b""):
            fail(f"src/connector/windows/{p.name} 应使用 CRLF 换行")
    for p in sorted(win_dir.glob("*.ps1")):
        data = p.read_bytes()
        if not data.startswith(b"\xef\xbb\xbf"):
            fail(f"src/connector/windows/{p.name} 缺少 UTF-8 BOM")
        try:
            data.decode("utf-8-sig")
        except UnicodeDecodeError:
            fail(f"src/connector/windows/{p.name} 不是合法 UTF-8")
        if b"\n" in data.replace(b"\r\n", b""):
            fail(f"src/connector/windows/{p.name} 应使用 CRLF 换行")

    def win_text(name: str) -> str:
        return (win_dir / name).read_text(encoding="utf-8-sig")

    for name, tokens in (
        ("connector.ps1", ("feedstock-connector-managed: v1", "app\\bin\\feedstock-connector.exe",
                           "FEEDSTOCK_CONNECTOR_CONTROL_ENTRY", "uninstall-connector-windows.ps1", "$LASTEXITCODE")),
        ("feedstock-connector-cli.ps1", ("feedstock-connector-managed: v1", "feedstock-connector-cli.exe",
                                         "$LASTEXITCODE", "uninstall")),
        ("feedstock-connector.ps1", ("feedstock-connector.exe", "$LASTEXITCODE")),
        ("install-connector-windows.ps1", ("RELEASE-INFO", "SHA256SUMS", "feedstock-connector.exe",
                                           "feedstock-connector-download.exe", "feedstock-connector-ingest.exe",
                                           "feedstock-connector-cli.exe", "feedstock-connector-tray.ps1",
                                           "TrustSystemCa", "NoTrustSystemCa", "PurgeData")),
        ("uninstall-connector-windows.ps1", ("PurgeData", "-Yes", "feedstock-connector-cli.exe")),
        ("feedstock-connector-tray.ps1", ("feedstock-connector", "feedstock-connector-tray")),
    ):
        text = win_text(name)
        for token in tokens:
            if token not in text:
                fail(f"src/connector/windows/{name} 缺少 {token!r}")
    for name in ("connector.ps1", "feedstock-connector-cli.ps1", "feedstock-connector.ps1"):
        text = win_text(name)
        if "node.exe" in text or "server.js" in text:
            fail(f"src/connector/windows/{name} 薄入口不应启动/匹配 Node 进程")
    for p in sorted(list(win_dir.glob("*.cmd")) + list(win_dir.glob("*.ps1"))):
        text = p.read_text(encoding="utf-8-sig", errors="replace")
        if re.search(r"package\.mjs|verify-package|BUILD-INFO|node_modules|package\.json|\.cjs|dist\\|runtime\\|"
                     r"\bnpm\b|feedstock-mcp|Invoke-Download|feedstock_download_file", text):
            fail(f"src/connector/windows/{p.name} 不应包含旧 Node/旧工具实现引用")

    # 交付验收脚本不应再依赖旧 Node 包布局/旧 helper/旧 BUILD-INFO。
    for path in (
        "scripts/e2e-installers.sh",
        "scripts/e2e-offline-packages.sh",
        "src/connector/README.md",
        "src/connector/config.example.json",
    ):
        text = (ROOT / path).read_text(encoding="utf-8", errors="replace")
        m = re.search(
            r"package\.mjs|verify-package\.(?:ts|mjs|js)|BUILD-INFO\.json|runtime/bin/node|runtime/node\.exe|"
            r"dist/server\.js|dist/cli\.js|dist/instance\.js|bin/feedstock-connector\.cjs|"
            r"connector-control\.sh|connector-cli-install\.sh|connector-cli\.sh|connector-ca-trust\.sh|"
            r"node\s+-e|NODE_IMAGE",
            text,
        )
        if m:
            fail(f"{path} 仍引用旧连接器包/Node 资产: {m.group(0)!r}")

    ok("连接器 Go 三二进制包/镜像/薄入口/Windows 模板与旧引用静态检查通过")


def main() -> int:
    check_mcp_download_command()
    check_package_manifest()
    check_bash_compatibility()
    check_center_offline_db_image()
    check_center_script_info()
    check_center_binary_delivery()
    check_connector_binary_delivery()
    print("deploy-static: OK")
    return 0


if __name__ == "__main__":
    sys.exit(main())
