#!/usr/bin/env python3
"""Linux 离线运维安装/更新包端到端验证。

流程：
  1. 用 scripts/package-center-offline.sh 与 scripts/package-connector-container.sh 从 HEAD 生成离线包；
  2. 解压并检查中心/连接器容器包内容（连接器包顶层 4 脚本、无 skills/源码/测试；package-info contents）；
  3. 在临时安装目录安装中心（离线镜像、自签部署 CA、启用连接器证书签发）；
  4. 创建数据源用户 alice，用隔离 HOME/XDG/CLI 目录安装容器化连接器（setup 在一次性容器内执行、
     自动签发证书、host 网络），验证 install.env/全局 CLI/当前指针/容器挂载；
  5. 经全局 CLI（任意目录 PATH 调用）验证 status/info --json、online 三态、start/stop/restart/logs；
  6. 经全局 CLI ingest（含 /data 路径与宿主绝对 local_disk_path 只读挂载）→ 检索 → ticket → 直连下载；
  7. 同目录重跑安装器升级：data/ 与 INSTALLED_AT 保留、旧 skills 目录清理、服务与检索恢复；
  8. 卸载：非交互无 --yes 拒绝；指针指向其他实例时默认卸载保留 data/、全局 CLI 与指针；
     从保留数据重装后 `uninstall --purge-data --yes` 彻底清理数据/CLI/指针；
  9. 敏感扫描：安装/升级/CLI/ingest/卸载输出、安装日志、install-info/install.env、connector.json
     （允许自身连接器凭据）不含密码、PAT、连接器凭据、ticket、私钥与原文标记；
  10. 默认清理临时容器、项目镜像、数据目录与工作目录。

本脚本不触碰开发栈（feedstock）、人工验收环境（feedstock-demo）；失败/清理信息不打印密码、PAT、
连接器凭据、ticket、私钥或原文。连接器验证使用工作目录内的隔离 HOME/XDG/CLI 目录，不写入真实
用户目录或系统路径；验收栈将中心 CONNECTOR_OFFLINE_AFTER 设为 8s（连接器心跳 2s）以验证 online=false。
"""
from __future__ import annotations

import argparse
import hashlib
import json
import os
import platform
import re
import shutil
import signal
import ssl
import subprocess
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid
from pathlib import Path

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent.parent
sys.path.insert(0, str(HERE))
sys.path.insert(0, str(HERE.parent / "e2e"))

import deploy_helpers as H  # noqa: E402
from e2e_common import Client, FatalError, expect, expect_eq, expect_status  # noqa: E402

RESERVED_PORTS = {8443, 8543, 9043, 9044, 9045, 9143, 9243, 9443, 9543, 9643, 9943}
# 验收栈中心离线阈值与连接器心跳间隔；用于在合理时间内验证 online=false 并保持 true 稳定。
CONNECTOR_OFFLINE_AFTER = "8s"
CONNECTOR_HEARTBEAT_MS = "2000"
STATUS_JSON_FIELDS = [
    "install_kind", "install_dir", "config_path", "pat_file",
    "center_url", "process_state", "online", "control_entry",
]
INFO_JSON_FIELDS = [
    "install_format", "install_kind", "install_dir", "config_path",
    "pat_file", "center_url", "control_entry", "source_version",
]
CONNECTOR_PACKAGE_FILES = {
    "install-connector.sh",
    "connector-control.sh",
    "connector-cli.sh",
    "connector-cli-install.sh",
    "docker/connector-compose.yaml",
    "docs/connector.md",
    "docs/connector-setup.md",
    "docs/center-install.md",
    "RELEASE-INFO",
    "images/manifest.env",
    "images/connector.tar",
}


def log(msg: str) -> None:
    print(f"[{time.strftime('%H:%M:%S')}] {msg}", flush=True)


def ok(msg: str) -> None:
    print(f"  ok  {msg}", flush=True)


def last_lines(text: str, n: int = 20) -> str:
    lines = [ln for ln in (text or "").splitlines() if ln.strip()]
    return "\n".join(lines[-n:])


def last_line(text: str) -> str:
    lines = [ln.strip() for ln in (text or "").splitlines() if ln.strip()]
    return lines[-1] if lines else ""


def last_json_line(text: str) -> dict:
    for line in reversed([ln.strip() for ln in (text or "").splitlines() if ln.strip()]):
        try:
            obj = json.loads(line)
        except Exception:  # noqa: BLE001
            continue
        if isinstance(obj, dict):
            return obj
    raise AssertionError("未找到 JSON 对象输出")


def docker_env() -> dict[str, str]:
    env = os.environ.copy()
    if not env.get("DOCKER_CONFIG"):
        env["DOCKER_CONFIG"] = str(ROOT / "tmp" / "docker-config")
    # compose 以 shell 环境覆盖 env 文件中的默认值；验收栈使用短离线阈值验证 online=false。
    env["CONNECTOR_OFFLINE_AFTER"] = CONNECTOR_OFFLINE_AFTER
    return env


def run(cmd: list[str], *, cwd: Path = ROOT, timeout: float = 900, check: bool = True,
        env: dict[str, str] | None = None) -> subprocess.CompletedProcess:
    proc = subprocess.run(
        cmd, cwd=str(cwd), env=docker_env() if env is None else env,
        stdin=subprocess.DEVNULL, capture_output=True, text=True, timeout=timeout,
    )
    if check and proc.returncode != 0:
        tail = last_lines((proc.stdout or "") + "\n" + (proc.stderr or ""), 20)
        raise FatalError(f"命令失败（rc={proc.returncode}）: {' '.join(cmd[:4])} ...\n{H.redact(tail)}")
    return proc


def load_package_info(path: Path) -> dict[str, str]:
    """读取打包脚本写入的 `key: value` 形式 package-info.txt（与 env 文件格式不同）。"""
    out: dict[str, str] = {}
    if not path.is_file():
        return out
    for line in path.read_text(encoding="utf-8", errors="replace").splitlines():
        if ":" not in line:
            continue
        key, value = line.split(":", 1)
        if key.strip():
            out[key.strip()] = value.strip()
    return out


def data_marker(base: Path, rels: list[str]) -> dict[str, tuple[int, str]]:
    out: dict[str, tuple[int, str]] = {}
    for rel in rels:
        p = base / rel
        out[rel] = (H.mode_of(p), H.sha256_file(p))
    return out


def container_mounts(project: str, service: str) -> list[str]:
    proc = run([
        "docker", "ps", "-q",
        "--filter", f"label=com.docker.compose.project={project}",
        "--filter", f"label=com.docker.compose.service={service}",
    ], check=False)
    cid = last_line(proc.stdout)
    expect(bool(cid), f"未找到容器 {project}/{service}")
    proc = run(["docker", "inspect", "-f", "{{range .Mounts}}{{.Destination}} {{end}}", cid], check=False)
    return [m for m in proc.stdout.split() if m]


def container_id(project: str, service: str) -> str:
    proc = run([
        "docker", "ps", "-q",
        "--filter", f"label=com.docker.compose.project={project}",
        "--filter", f"label=com.docker.compose.service={service}",
    ], check=False)
    return last_line(proc.stdout)


def host_arch() -> str:
    machine = platform.machine().lower()
    if machine in ("x86_64", "amd64"):
        return "amd64"
    if machine in ("aarch64", "arm64"):
        return "arm64"
    return machine


def existing_package(out_dir: Path, prefix: str, version: str) -> Path:
    name = f"{prefix}-{version}-linux-{host_arch()}.tar.gz"
    path = out_dir / name
    if not path.is_file():
        raise FatalError(f"未找到当前 HEAD 版本 {version} 的已有包: {path}；请先运行对应打包脚本并检查构建日志")
    return path


def extract(tar_path: Path, dest: Path) -> Path:
    dest.mkdir(parents=True, exist_ok=True)
    run(["tar", "-xzf", str(tar_path), "-C", str(dest)])
    dirs = [p for p in dest.iterdir() if p.is_dir()]
    if len(dirs) != 1:
        raise FatalError(f"发布包顶层目录数量异常: {dest}")
    return dirs[0]


def wait_online(client: Client, connector_id: str, timeout: float = 30) -> None:
    deadline = time.time() + timeout
    while time.time() < deadline:
        r = client.call("POST", "/connectors/list")
        if r.status == 200 and isinstance(r.data, list):
            for item in r.data:
                if isinstance(item, dict) and item.get("connector_id") == connector_id and item.get("online"):
                    return
        time.sleep(1)
    raise FatalError("连接器未在预期时间内 online")


def search_project(client: Client, name: str) -> dict:
    r = client.call("POST", "/search", query={"q": name, "search_mode": "keyword"})
    expect_status(r, 200, label="search")
    for item in (r.data or {}).get("items", []):
        if isinstance(item, dict) and item.get("project_name") == name:
            return item
    raise AssertionError(f"检索未命中项目: {name}")


def project_detail(client: Client, project_id: str) -> dict:
    r = client.call("POST", "/projects/detail", query={"project_id": project_id})
    expect_status(r, 200, label="project detail")
    return r.data or {}


def main() -> int:
    parser = argparse.ArgumentParser(description="Linux 离线安装/更新包端到端验证")
    parser.add_argument("--keep-work", action="store_true", help="保留临时安装目录与栈用于排查")
    parser.add_argument("--rebuild", action="store_true",
                        help="强制重新构建镜像与离线包（默认自动复用当前 HEAD 已有包/镜像）")
    parser.add_argument("--center-port", type=int, default=9153)
    parser.add_argument("--connector-port", type=int, default=9654)
    parser.add_argument("--work-dir", type=Path, default=None)
    args = parser.parse_args()

    if args.center_port in RESERVED_PORTS or args.connector_port in RESERVED_PORTS:
        raise FatalError("中心/连接器端口为保留端口，请改用其他端口")
    if args.center_port == args.connector_port:
        raise FatalError("中心端口与连接器端口不能相同")
    if not H.port_is_free(args.center_port) or not H.port_is_free(args.connector_port):
        raise FatalError("目标端口已被占用，请改用空闲端口")

    work = args.work_dir if args.work_dir else ROOT / "tmp" / "offline-e2e" / f"run-{uuid.uuid4().hex[:10]}"
    work = work.resolve()
    if work.exists() and any(work.iterdir()):
        raise FatalError(f"工作目录非空: {work}")
    work.mkdir(parents=True, exist_ok=True)
    center_install = work / "install" / "center"
    connector_install = work / "install" / "connector"
    center_project = "feedstock-offline-eval-center"
    connector_project = "feedstock-offline-eval-connector"
    # 隔离 HOME/XDG/全局 CLI 目录与临时 cwd；不触碰真实 ~/.local/bin、~/.config/feedstock-connector、/usr/local/bin。
    home = work / "home"
    xdg_config = work / "xdg-config"
    xdg_data = work / "xdg-data"
    xdg_cache = work / "xdg-cache"
    cli_dir = work / "cli-bin"
    cwd_elsewhere = work / "cwd-elsewhere"
    for d in (home, xdg_config, xdg_data, xdg_cache, cli_dir, cwd_elsewhere):
        d.mkdir(parents=True, exist_ok=True)
    cli_path = cli_dir / "feedstock-connector"
    pointer_path = xdg_config / "feedstock-connector" / "current"
    connector_data = connector_install / "data"
    connector_config = connector_data / "connector.json"
    connector_secrets = connector_data / "secrets"
    connector_pat = connector_secrets / "pat.txt"
    connector_ca = connector_secrets / "ca.crt"
    connector_storage = connector_data / "storage"

    def conn_env(overrides: dict[str, str] | None = None) -> dict[str, str]:
        env = docker_env()
        for k in (
            "FEEDSTOCK_CONNECTOR_HOME", "FEEDSTOCK_PAT", "FEEDSTOCK_PAT_FILE", "FEEDSTOCK_USERNAME",
            "CONNECTOR_INSTALL_DIR", "CONNECTOR_INSTALL_PROJECT", "CONNECTOR_INSTALL_PORT",
            "CONNECTOR_INSTALL_NON_INTERACTIVE", "CONNECTOR_INSTALL_CLI_DIR", "CONNECTOR_INSTALL_FORCE_CLI",
            "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME",
        ):
            env.pop(k, None)
        env["HOME"] = str(home)
        env["XDG_CONFIG_HOME"] = str(xdg_config)
        env["XDG_DATA_HOME"] = str(xdg_data)
        env["XDG_CACHE_HOME"] = str(xdg_cache)
        env["PATH"] = f"{cli_dir}:{env.get('PATH', '')}"
        if overrides:
            env.update(overrides)
        return env

    captures: list[tuple[str, str, str]] = []

    def capture(label: str, text: str, mode: str = "default") -> None:
        captures.append((label, text, mode))

    def capture_proc(label: str, proc: subprocess.CompletedProcess, mode: str = "default") -> None:
        capture(label, f"$ {label}\n--- stdout ---\n{proc.stdout}\n--- stderr ---\n{proc.stderr}\n", mode)

    secrets: dict[str, list[str]] = {}

    def add_secret(cat: str, value: str | None) -> None:
        if isinstance(value, str) and len(value) >= 6:
            lst = secrets.setdefault(cat, [])
            if value not in lst:
                lst.append(value)

    def run_cli(cli_args: list[str], *, label: str, timeout: float = 180,
                overrides: dict[str, str] | None = None, cwd: Path | None = None,
                capture_output: bool = True) -> subprocess.CompletedProcess:
        proc = run(["feedstock-connector", *cli_args], cwd=cwd or cwd_elsewhere, timeout=timeout,
                   check=False, env=conn_env(overrides))
        if capture_output:
            capture_proc(label, proc)
        return proc

    def run_connector_installer(label: str, install_dir: Path, *, port: int, cli_dir_arg: Path | None,
                                setup_args: list[str], timeout: float = 600) -> subprocess.CompletedProcess:
        cmd = [
            "bash", str(connector_pkg / "install-connector.sh"), "--non-interactive",
            "--install-dir", str(install_dir), "--port", str(port),
            "--project-name", connector_project,
        ]
        if cli_dir_arg is not None:
            cmd += ["--cli-dir", str(cli_dir_arg)]
        if setup_args:
            cmd += ["--", *setup_args]
        proc = run(cmd, cwd=connector_pkg, timeout=timeout, check=False, env=conn_env())
        capture_proc(label, proc)
        return proc

    def assert_rc(proc: subprocess.CompletedProcess, want: int, label: str) -> None:
        if proc.returncode != want:
            tail = last_lines((proc.stdout or "") + "\n" + (proc.stderr or ""), 20)
            raise AssertionError(f"{label}: 期望 rc={want}，实际 rc={proc.returncode}\n{H.redact(tail)}")

    def cli_json(cli_args: list[str], *, label: str, prefix: list[str] | None = None,
                 overrides: dict[str, str] | None = None, capture_output: bool = True) -> tuple[subprocess.CompletedProcess, dict]:
        proc = run_cli([*(prefix or []), *cli_args], label=label, overrides=overrides, capture_output=capture_output)
        assert_rc(proc, 0, label)
        expect((proc.stderr or "").strip() == "", f"{label} stderr 应为空（stdout 仅 JSON）")
        try:
            data = json.loads((proc.stdout or "").strip())
        except Exception as exc:  # noqa: BLE001
            raise AssertionError(f"{label} 输出不是合法 JSON（{type(exc).__name__}）")
        expect(isinstance(data, dict), f"{label} 输出不是 JSON 对象")
        return proc, data

    def check_status(data: dict, *, install_dir: Path, process_state: str, online, center_url: str) -> None:
        expect_eq(list(data.keys()), STATUS_JSON_FIELDS, "status --json 固定字段/顺序")
        expect_eq(data.get("install_kind"), "container", "status install_kind")
        expect_eq(data.get("install_dir"), str(install_dir), "status install_dir")
        expect_eq(data.get("config_path"), str(install_dir / "data" / "connector.json"), "status config_path")
        expect_eq(data.get("pat_file"), str(install_dir / "data" / "secrets" / "pat.txt"), "status pat_file")
        expect_eq(data.get("control_entry"), str(install_dir / "connector.sh"), "status control_entry")
        expect_eq(data.get("center_url"), center_url, "status center_url")
        expect_eq(data.get("process_state"), process_state, "status process_state")
        if online == "any":
            expect(data.get("online") in (True, False, "unknown"), "status online 三态取值非法")
        elif online == "bool":
            expect(isinstance(data.get("online"), bool), "status online 应为布尔")
        else:
            expect_eq(data.get("online"), online, "status online")

    def check_info(data: dict, *, install_dir: Path, version: str, center_url: str) -> None:
        expect_eq(list(data.keys()), INFO_JSON_FIELDS, "info --json 固定字段/顺序")
        expect_eq(data.get("install_format"), 1, "info install_format")
        expect_eq(data.get("install_kind"), "container", "info install_kind")
        expect_eq(data.get("install_dir"), str(install_dir), "info install_dir")
        expect_eq(data.get("config_path"), str(install_dir / "data" / "connector.json"), "info config_path")
        expect_eq(data.get("pat_file"), str(install_dir / "data" / "secrets" / "pat.txt"), "info pat_file")
        expect_eq(data.get("control_entry"), str(install_dir / "connector.sh"), "info control_entry")
        expect_eq(data.get("center_url"), center_url, "info center_url")
        expect_eq(data.get("source_version"), version, "info source_version")

    def wait_cli_state(*, install_dir: Path, want_state: str, want_online,
                       prefix: list[str] | None = None, timeout: float = 45) -> dict:
        deadline = time.time() + timeout
        last = "未开始"
        while time.time() < deadline:
            proc = run_cli([*(prefix or []), "status", "--json"], label="status-poll", capture_output=False)
            if proc.returncode == 0:
                try:
                    data = json.loads((proc.stdout or "").strip())
                except Exception:  # noqa: BLE001
                    data = None
                if isinstance(data, dict):
                    last = f"state={data.get('process_state')} online={data.get('online')}"
                    if data.get("process_state") == want_state and (
                        want_online is None or data.get("online") == want_online
                    ):
                        return data
            time.sleep(0.5)
        raise FatalError(f"连接器未在 {timeout}s 内达到 state={want_state} online={want_online}（{last}）")

    def stop_connector_process() -> None:
        """兜底停止连接器：校验 /proc/<pid>/cmdline 含 server.js 后终止（独立包才有 pid 文件）。"""
        pid_file = connector_install / ".run" / "connector.pid"
        if not pid_file.is_file():
            return
        try:
            pid = int(pid_file.read_text(encoding="utf-8", errors="replace").strip().splitlines()[0].strip())
        except Exception:  # noqa: BLE001
            return
        if pid <= 1:
            return
        try:
            cmdline = Path(f"/proc/{pid}/cmdline").read_bytes().replace(b"\0", b" ").decode("utf-8", "replace")
        except OSError:
            return
        if "server.js" not in cmdline:
            return
        try:
            os.kill(pid, signal.SIGTERM)
        except OSError:
            return
        deadline = time.time() + 8
        while time.time() < deadline:
            try:
                os.kill(pid, 0)
            except OSError:
                return
            time.sleep(0.2)
        try:
            os.kill(pid, signal.SIGKILL)
        except OSError:
            pass

    def cleanup_connector_project() -> None:
        """兜底清理连接器 Compose 项目的容器/网络（正常路径已由 uninstall 处理）。"""
        ids = run(["docker", "ps", "-aq", "--filter", f"label=com.docker.compose.project={connector_project}"],
                  check=False).stdout.split()
        for cid in ids:
            run(["docker", "rm", "-f", cid], check=False)
        nets = run(["docker", "network", "ls", "-q", "--filter", f"label=com.docker.compose.project={connector_project}"],
                   check=False).stdout.split()
        for net in nets:
            run(["docker", "network", "rm", net], check=False)

    project_images: list[str] = []
    success = False
    head_version = run(["git", "rev-parse", "--short=9", "HEAD"]).stdout.strip()
    expect(bool(head_version), "无法解析当前 HEAD 版本")
    ca_fp = ""
    connector_pkg: Path = work / "extract" / "connector"
    connector_id = ""
    alice_pat = ""
    project_name = ""
    fixture_hash = ""
    host_hash = ""
    try:
        log(f"检查离线包（HEAD {head_version}；当前版本已有包/镜像则复用）")
        build_args = ["--rebuild"] if args.rebuild else []
        run(["bash", "scripts/package-center-offline.sh", *build_args])
        run(["bash", "scripts/package-connector-container.sh", *build_args])
        center_tar = existing_package(ROOT / "tmp" / "center-package-offline", "feedstock-center", head_version)
        connector_tar = existing_package(ROOT / "tmp" / "connector-container-package", "feedstock-connector", head_version)
        expect(center_tar.is_file(), f"中心离线包不存在: {center_tar}")
        expect(connector_tar.is_file(), f"连接器容器包不存在: {connector_tar}")
        center_pkg = extract(center_tar, work / "extract" / "center")
        connector_pkg = extract(connector_tar, work / "extract" / "connector")
        expect((center_pkg / "images" / "manifest.env").is_file(), "中心离线包缺少 images/manifest.env")
        expect((connector_pkg / "images" / "manifest.env").is_file(), "连接器容器包缺少 images/manifest.env")
        expect(not (center_pkg / "src").exists() and not (center_pkg / "web").exists(),
               "中心离线包不应包含源码/构建文件（src/、web/）")
        expect(not (center_pkg / "go.mod").exists(), "中心离线包不应包含 go.mod")
        expect((center_pkg / "docs" / "center-install.md").is_file(), "中心离线包缺少安装文档")

        # 容器包内容：顶层 4 脚本 + Compose + 文档 + 镜像；无 skills/源码/测试/开发文档。
        actual_files = {str(p.relative_to(connector_pkg)) for p in connector_pkg.rglob("*") if p.is_file()}
        expect_eq(actual_files, CONNECTOR_PACKAGE_FILES, "连接器容器包文件清单（顶层 4 脚本、无 skills/源码）")
        for name in ("install-connector.sh", "connector-control.sh", "connector-cli.sh", "connector-cli-install.sh"):
            expect(os.access(connector_pkg / name, os.X_OK), f"连接器容器包内 {name} 应可执行")
        expect(not (connector_pkg / "skills").exists(), "连接器容器包不应包含 skills/（SKILL 独立打包交付）")
        expect((connector_pkg / "docs" / "connector-setup.md").is_file(), "连接器容器包缺少安装文档")
        pinfo = load_package_info(ROOT / "tmp" / "connector-container-package" / "package-info.txt")
        expect_eq(pinfo.get("contents"), "installer-control-cli-and-image", "连接器容器包 package-info contents")
        expect_eq(pinfo.get("version"), head_version, "连接器容器包 package-info version")
        expect_eq(pinfo.get("mode"), "container-offline-image", "连接器容器包 package-info mode")
        expect_eq(pinfo.get("image"), f"feedstock-connector:{head_version}", "连接器容器包 package-info image")
        for path in H.CONTAINER_PACKAGE_INPUT_PATHS:
            dirty = run(["git", "status", "--porcelain", "--", path], check=False).stdout.strip()
            expect(not dirty, f"容器包输入存在未提交修改（{path}）；请提交后重新构建离线包")
        center_version = H.load_env_file(center_pkg / "RELEASE-INFO").get("version", "")
        connector_version = H.load_env_file(connector_pkg / "RELEASE-INFO").get("version", "")
        expect(bool(center_version) and bool(connector_version), "发布包 RELEASE-INFO 缺少 version")
        expect_eq(center_version, head_version, "中心离线包版本与当前 HEAD 匹配")
        expect_eq(connector_version, head_version, "连接器容器包版本与当前 HEAD 匹配")
        project_images = [
            f"{center_project}-center:{center_version}",
            f"{center_project}-embedding:{center_version}",
            f"{connector_project}-connector:{connector_version}",
        ]
        ok(f"离线包就绪：中心 {center_tar.name}，连接器 {connector_tar.name}")

        log("安装中心（离线镜像、自签部署 CA、启用连接器证书签发）")
        c_install = run(["bash", str(center_pkg / "install-center.sh"), "--non-interactive",
                         "--install-dir", str(center_install), "--host", "127.0.0.1", "--port", str(args.center_port),
                         "--project-name", center_project, "--tls-mode", "self-signed", "--issuance", "on"],
                        timeout=1500, check=False)
        capture_proc("center:install", c_install)
        assert_rc(c_install, 0, "中心安装")
        c_status = run(["bash", str(center_install / "center.sh"), "status"], check=False)
        capture_proc("center:status", c_status)
        assert_rc(c_status, 0, "center.sh status")
        center_mounts = container_mounts(center_project, "center")
        expect("/data" in center_mounts, "中心容器未挂载运行时数据目录 /data")
        expect("/app" not in center_mounts, "中心容器不应挂载 app/（应用代码与静态资源应在镜像内）")
        center_cid = container_id(center_project, "center")
        center_env_raw = run(["docker", "inspect", "-f", "{{range .Config.Env}}{{println .}}{{end}}", center_cid]).stdout
        expect(f"CONNECTOR_OFFLINE_AFTER={CONNECTOR_OFFLINE_AFTER}" in center_env_raw.splitlines(),
               "验收栈中心 CONNECTOR_OFFLINE_AFTER 应生效")
        ca_path = center_install / "app" / "tmp" / "certs" / "ca.crt"
        ca_fp = H.cert_fingerprint(ca_path)
        center_url = f"https://127.0.0.1:{args.center_port}"
        initial_admin_pw = last_line(run(["bash", str(center_install / "center.sh"), "read-password"]).stdout)
        expect(bool(initial_admin_pw), "未读到中心初始密码")
        add_secret("passwords", initial_admin_pw)

        log("初始化管理员与数据源用户 alice")
        admin = Client(center_url, center_url, ca=str(ca_path), name="offline-admin")
        r = admin.call("POST", "/auth/login", json_body={"username": "admin", "password": initial_admin_pw}, origin=True)
        expect_status(r, 200, label="admin initial login")
        expect_eq((r.data or {}).get("password_change_required"), True, "admin password_change_required")
        admin_new_pw = "AdminNew-" + uuid.uuid4().hex[:12] + "9"
        add_secret("passwords", admin_new_pw)
        r = admin.call("POST", "/auth/password", json_body={"current_password": initial_admin_pw, "new_password": admin_new_pw}, origin=True)
        expect_status(r, 204, label="admin change password")
        r = admin.call("POST", "/auth/login", json_body={"username": "admin", "password": admin_new_pw}, origin=True)
        expect_status(r, 200, label="admin login after change")
        r = admin.call("POST", "/users/create", json_body={"username": "alice", "display_name": "资源所有者 Alice"})
        expect_status(r, 201, label="create alice")
        alice_initial_pw = (r.data or {}).get("initial_password", "")
        expect(bool(alice_initial_pw), "创建 alice 未返回初始密码")
        add_secret("passwords", alice_initial_pw)
        expect_status(admin.call("POST", "/auth/me"), 200, label="admin me")
        ok("中心与管理员、alice 就绪")

        log("安装容器化连接器（setup 在一次性容器内执行，自动签发证书；隔离 HOME/XDG/CLI 与指针）")
        (connector_install / "data").mkdir(parents=True, exist_ok=True)
        alice_pw_file = connector_data / "alice.pw"
        alice_new_file = connector_data / "alice-new.pw"
        alice_new_pw = "AliceNew-" + uuid.uuid4().hex[:12] + "7"
        add_secret("passwords", alice_new_pw)
        alice_pw_file.write_text(alice_initial_pw + "\n", encoding="utf-8")
        alice_new_file.write_text(alice_new_pw + "\n", encoding="utf-8")
        os.chmod(alice_pw_file, 0o600)
        os.chmod(alice_new_file, 0o600)
        conn_url = f"https://127.0.0.1:{args.connector_port}"
        public_fetch_url = f"{conn_url}/v1/files/content"
        setup_args = [
            "--non-interactive",
            "--center-url", center_url, "--ca-fingerprint", ca_fp,
            "--username", "alice", "--password-file", "/data/alice.pw",
            "--new-password-file", "/data/alice-new.pw",
            "--public-fetch-url", public_fetch_url,
            "--heartbeat-interval-ms", CONNECTOR_HEARTBEAT_MS,
        ]
        install_proc = run_connector_installer("connector:install", connector_install, port=args.connector_port,
                                               cli_dir_arg=cli_dir, setup_args=setup_args)
        assert_rc(install_proc, 0, "连接器容器安装")
        iout = (install_proc.stdout or "") + "\n" + (install_proc.stderr or "")
        expect("Setup 完成" in iout, "安装输出未显示 Setup 完成")
        expect("connector.json" in iout and "pat.txt" in iout, "安装输出未给出 connector.json/PAT 位置")

        # 布局、install.env、install-info、控制入口、无 skills
        for rel, want_mode in (
            ("connector.sh", 0o755),
            ("connector.env", 0o600),
            ("install.env", 0o644),
            ("install-info.txt", 0o644),
            ("app/docker/connector-compose.yaml", None),
            ("app/docs/connector-setup.md", None),
            ("data/connector.json", 0o600),
            ("data/secrets/pat.txt", 0o600),
            ("data/secrets/ca.crt", 0o600),
            ("data/secrets/tls.crt", 0o600),
            ("data/secrets/tls.key", 0o600),
            ("data/storage", 0o700),
        ):
            p = connector_install / rel
            expect(p.exists(), f"容器安装布局缺少 {rel}")
            if want_mode is not None:
                expect_eq(H.mode_of(p), want_mode, f"{rel} 权限")
        expect(os.access(connector_install / "connector.sh", os.X_OK), "connector.sh 不可执行")
        expect_eq(H.sha256_file(connector_install / "connector.sh"),
                  H.sha256_file(connector_pkg / "connector-control.sh"), "connector.sh 应为包内模板副本")
        for rel in ("skills", "data/skills"):
            expect(not (connector_install / rel).exists(), f"连接器安装目录不应包含 {rel}")
        state = H.load_env_file(connector_install / "install.env")
        expect_eq(state.get("INSTALL_FORMAT"), "1", "install.env INSTALL_FORMAT")
        expect_eq(state.get("INSTALL_KIND"), "container", "install.env INSTALL_KIND")
        expect_eq(state.get("INSTALL_DIR"), str(connector_install), "install.env INSTALL_DIR")
        expect_eq(state.get("PROJECT_NAME"), connector_project, "install.env PROJECT_NAME")
        expect_eq(state.get("CONNECTOR_PORT"), str(args.connector_port), "install.env CONNECTOR_PORT")
        expect_eq(state.get("CONNECTOR_DATA_DIR"), str(connector_data), "install.env CONNECTOR_DATA_DIR")
        expect_eq(state.get("SOURCE_VERSION"), head_version, "install.env SOURCE_VERSION")
        expect(bool(state.get("INSTALLED_AT")), "install.env 缺少 INSTALLED_AT")
        expect_eq(state.get("GLOBAL_CLI_PATH"), str(cli_path), "install.env GLOBAL_CLI_PATH")
        install_info_txt = (connector_install / "install-info.txt").read_text(encoding="utf-8", errors="replace")
        capture("connector:install-info.txt", install_info_txt)
        expect("container" in install_info_txt, "install-info.txt 未说明安装类型")
        expect(str(connector_install) in install_info_txt and str(cli_path) in install_info_txt,
               "install-info.txt 缺少安装目录/全局 CLI")
        expect("skills" not in install_info_txt and "技能" not in install_info_txt, "install-info.txt 不应提及技能目录")
        capture("connector:install.env", (connector_install / "install.env").read_text(encoding="utf-8", errors="replace"))
        # 全局 CLI 与当前指针
        expect(cli_path.is_file(), "未安装全局 CLI")
        expect(os.access(cli_path, os.X_OK), "全局 CLI 不可执行")
        cli_text = cli_path.read_text(encoding="utf-8", errors="replace")
        expect("# feedstock-connector-managed: v1" in cli_text.splitlines(), "全局 CLI 缺少所有权 marker")
        expect("@FEEDSTOCK_CONNECTOR_VERSION@" not in cli_text, "全局 CLI 仍含未替换版本占位符")
        expect(pointer_path.is_file() and not pointer_path.is_symlink(), "当前实例指针未生成")
        expect_eq(H.mode_of(pointer_path), 0o600, "当前实例指针文件权限")
        expect_eq(H.mode_of(pointer_path.parent), 0o700, "当前实例指针目录权限")
        expect_eq(pointer_path.read_text(encoding="utf-8").strip(), str(connector_install), "当前实例指针内容")
        expect_eq(shutil.which("feedstock-connector", path=conn_env()["PATH"]), str(cli_path), "PATH 应解析到隔离全局 CLI")
        # 连接器配置/PAT（登记为秘密，供最终扫描使用）与中心在线确认
        connector_cfg_text = connector_config.read_text(encoding="utf-8")
        connector_cfg = json.loads(connector_cfg_text)
        connector_id = connector_cfg.get("connector_id") or ""
        expect(bool(connector_id) and re.match(r"^[0-9a-f-]{36}$", connector_id), "connector.json connector_id 非法")
        connector_credential = connector_cfg.get("credential") or ""
        expect(connector_credential.startswith("fsc_") and len(connector_credential) >= 20,
               "connector.json credential 格式异常")
        add_secret("connector_credentials", connector_credential)
        alice_pat = connector_pat.read_text(encoding="utf-8").strip()
        expect(alice_pat.startswith("fspat_") and len(alice_pat) >= 20, "secrets/pat.txt PAT 格式异常")
        add_secret("pats", alice_pat)
        alice = Client(center_url, center_url, ca=str(ca_path), name="offline-alice-pat")
        alice.bearer = alice_pat
        wait_online(alice, connector_id)
        capture("connector:connector.json", connector_cfg_text, mode="connector_json")
        ok("容器安装布局、install.env、全局 CLI、当前指针与连接器配置通过")

        # 全局 CLI 帮助/版本/退出码（任意 cwd，通过 PATH）
        for cli_args in (["--help"], ["-h"], ["help"], ["help", "status"], ["status", "--help"], ["uninstall", "--help"], ["--version"]):
            p = run_cli(cli_args, label="connector:cli-" + "-".join(cli_args).replace("--", ""))
            assert_rc(p, 0, f"feedstock-connector {' '.join(cli_args)}")
        hp = run_cli(["--help"], label="connector:cli-help")
        hout = (hp.stdout or "") + (hp.stderr or "")
        for token in ("feedstock-connector", "status", "ingest", "uninstall", "--home", "--json", "示例"):
            expect(token in hout, f"全局 CLI 帮助缺少 {token}")
        vp = run_cli(["--version"], label="connector:cli-version")
        vtxt = (vp.stdout or "").strip()
        expect(vtxt.startswith("feedstock-connector "), "全局 CLI --version 输出格式异常")
        expect(head_version in vtxt, "全局 CLI --version 未包含版本")
        for bad in (["no-such-command"], ["status", "--bad-option"], ["start", "--bad"]):
            bp = run_cli(bad, label="connector:cli-bad-" + "-".join(a.replace("--", "") for a in bad))
            assert_rc(bp, 2, f"全局 CLI 非法命令/参数: {' '.join(bad)}")
            bout = (bp.stdout or "") + (bp.stderr or "")
            expect("下一步" in bout or "feedstock-connector" in bout, "非法命令提示应给出下一步或命令")

        log("验证 status/info --json、在线三态、start/stop/restart/logs 与容器挂载")
        wait_cli_state(install_dir=connector_install, want_state="running", want_online=True)
        st_proc, st = cli_json(["status", "--json"], label="connector:status-running")
        check_status(st, install_dir=connector_install, process_state="running", online=True, center_url=center_url)
        info_proc, info = cli_json(["info", "--json"], label="connector:info")
        check_info(info, install_dir=connector_install, version=head_version, center_url=center_url)
        # 直接调用实例控制入口 status/info --json 同样返回固定字段
        direct = run(["bash", str(connector_install / "connector.sh"), "status", "--json"], env=conn_env(), check=False)
        capture_proc("connector:direct-status-json", direct)
        assert_rc(direct, 0, "connector.sh status --json")
        direct_data = json.loads((direct.stdout or "").strip())
        check_status(direct_data, install_dir=connector_install, process_state="running", online=True, center_url=center_url)
        direct_human = run(["bash", str(connector_install / "connector.sh"), "status"], env=conn_env(), check=False)
        capture_proc("connector:direct-status-human", direct_human)
        assert_rc(direct_human, 0, "connector.sh status")
        expect("安装" in ((direct_human.stdout or "") + (direct_human.stderr or "")), "connector.sh status 人类输出异常")
        expect_eq(container_mounts(connector_project, "connector"), ["/data"],
                  "连接器容器只应挂载运行时数据目录 /data")
        containers_before = container_id(connector_project, "connector")
        data_rels = [
            "data/connector.json", "data/secrets/pat.txt", "data/secrets/ca.crt",
            "data/secrets/tls.crt", "data/secrets/tls.key",
        ]
        data_before = data_marker(connector_install, data_rels)
        # restart：替换容器、保留 data/
        restart = run_cli(["restart"], label="connector:cli-restart", timeout=180)
        assert_rc(restart, 0, "全局 CLI restart")
        wait_cli_state(install_dir=connector_install, want_state="running", want_online=True)
        cli_json(["status", "--json"], label="connector:status-after-restart")
        containers_after = container_id(connector_project, "connector")
        expect(containers_after != containers_before and bool(containers_after), "restart 应重建连接器容器")
        expect_eq(data_marker(connector_install, data_rels), data_before, "restart 后 data/ 应保留")
        expect_eq(container_mounts(connector_project, "connector"), ["/data"], "restart 后容器挂载应仍只有 /data")
        # logs（容器 Compose 日志）
        logs_proc = run_cli(["logs", "--lines", "50"], label="connector:cli-logs")
        assert_rc(logs_proc, 0, "全局 CLI logs")
        lout = (logs_proc.stdout or "") + (logs_proc.stderr or "")
        expect(lout.strip() != "", "logs 输出为空")
        # stop：容器停止、online 最终 false、data/ 保留
        stop = run_cli(["stop"], label="connector:cli-stop", timeout=180)
        assert_rc(stop, 0, "全局 CLI stop")
        expect_eq(container_id(connector_project, "connector"), "", "stop 后连接器容器应移除")
        wait_cli_state(install_dir=connector_install, want_state="stopped", want_online=False)
        _, stopped = cli_json(["status", "--json"], label="connector:status-stopped")
        check_status(stopped, install_dir=connector_install, process_state="stopped", online=False, center_url=center_url)
        expect_eq(data_marker(connector_install, data_rels), data_before, "stop 后 data/ 应保留")
        # start：恢复运行
        start = run_cli(["start"], label="connector:cli-start", timeout=180)
        assert_rc(start, 0, "全局 CLI start")
        wait_cli_state(install_dir=connector_install, want_state="running", want_online=True)
        _, started = cli_json(["status", "--json"], label="connector:status-started")
        check_status(started, install_dir=connector_install, process_state="running", online=True, center_url=center_url)
        expect_eq(data_marker(connector_install, data_rels), data_before, "start 后 data/ 应保留")
        expect_eq(container_mounts(connector_project, "connector"), ["/data"], "start 后容器挂载应仍只有 /data")
        # online unknown：临时移走 PAT 文件（只读探测失败 → unknown），随后恢复
        pat_bytes = connector_pat.read_bytes()
        pat_mode = H.mode_of(connector_pat)
        hidden = connector_secrets / "pat.txt.hidden"
        os.replace(connector_pat, hidden)
        try:
            _, unk = cli_json(["status", "--json"], label="connector:status-unknown")
            check_status(unk, install_dir=connector_install, process_state="running", online="unknown", center_url=center_url)
        finally:
            os.replace(hidden, connector_pat)
            os.chmod(connector_pat, pat_mode)
        expect_eq(connector_pat.read_bytes(), pat_bytes, "PAT 文件恢复后内容应一致")
        ok("status/info、online 三态、启停重启、logs 与挂载通过")

        log("验证 ingest（/data 兼容 + 宿主绝对 local_disk_path 只读挂载）→ 检索 → ticket → 直连下载 hash")
        fixture = connector_data / "fixture" / "hello.txt"
        fixture.parent.mkdir(parents=True, exist_ok=True)
        fixture_marker = "FEEDSTOCK-OFFLINE-RAW-" + uuid.uuid4().hex[:8].upper()
        fixture_text = "feedstock offline package e2e " + uuid.uuid4().hex + " " + fixture_marker + "\n"
        fixture.write_text(fixture_text, encoding="utf-8")
        fixture_hash = H.sha256_file(fixture)
        add_secret("raw_markers", fixture_marker)
        project_name = "离线安装包验证项目-" + uuid.uuid4().hex[:8]
        # 宿主绝对路径（位于安装目录/data 之外）：由控制入口只读挂载进 ingest 容器。
        ingest_src = work / "ingest-src"
        ingest_src.mkdir(parents=True, exist_ok=True)
        host_file = ingest_src / "host-note.md"
        host_marker = "FEEDSTOCK-OFFLINE-HOST-RAW-" + uuid.uuid4().hex[:8].upper()
        host_text = f"# 宿主路径夹具\n\n唯一原文标记: {host_marker}\n"
        host_file.write_text(host_text, encoding="utf-8")
        os.chmod(host_file, 0o644)
        host_file = host_file.resolve()
        host_hash = H.sha256_file(host_file)
        add_secret("raw_markers", host_marker)
        request_path = work / "ingest-request.json"
        request_path.write_text(json.dumps({
            "schema_version": "1",
            "project": {"name": project_name, "summary": "离线安装/更新包端到端验证项目。", "tags": ["离线安装", "容器"]},
            "files": [
                {
                    "path": "fixture/hello.txt", "local_disk_path": "/data/fixture/hello.txt",
                    "summary": "离线安装包验证夹具（/data 兼容路径）。", "content_hash": fixture_hash, "classification": "L1",
                },
                {
                    "path": "host-note.md", "local_disk_path": str(host_file),
                    "summary": "宿主绝对路径只读挂载夹具。", "content_hash": host_hash, "classification": "L1",
                },
            ],
        }, ensure_ascii=False), encoding="utf-8")
        ingest = run_cli(["ingest", "--request", str(request_path)], label="connector:cli-ingest", timeout=300)
        assert_rc(ingest, 0, "全局 CLI ingest")
        ingest_out = (ingest.stdout or "") + "\n" + (ingest.stderr or "")
        ingest_json = last_json_line(ingest.stdout)
        expect_eq(ingest_json.get("status"), "created", "ingest status")
        project_id = ingest_json.get("project_id")
        expect(bool(project_id), "ingest 未返回 project_id")
        card = search_project(alice, project_name)
        expect_eq(card.get("project_id"), project_id, "search project_id")
        detail = project_detail(alice, project_id)
        files = {f.get("path"): f for f in (detail.get("files") or [])}
        expect("fixture/hello.txt" in files, "项目详情缺少 /data 夹具")
        expect("host-note.md" in files, "项目详情缺少宿主路径夹具")
        expect_eq(files["fixture/hello.txt"].get("content_hash"), fixture_hash, "fixture content_hash")
        expect_eq(files["host-note.md"].get("content_hash"), host_hash, "host-note content_hash")

        def fetch_and_download(rel_path: str, expected_bytes: bytes, expected_hash: str, label: str) -> None:
            file_id = files[rel_path]["file_id"]
            ticket_r = alice.call("POST", "/files/fetch-ticket", query={"file_id": file_id})
            expect_status(ticket_r, 200, label=f"{label} fetch-ticket")
            ticket_data = ticket_r.data or {}
            ticket = ticket_data.get("ticket", "")
            expect(bool(ticket), f"{label} ticket 为空")
            add_secret("tickets", ticket)
            url = ticket_data["connector_url"] + "?" + urllib.parse.urlencode({"file_id": file_id})
            req = urllib.request.Request(url, method="POST")
            req.add_header("Authorization", "Bearer " + ticket)
            ctx = ssl.create_default_context(cafile=str(ca_path))
            with urllib.request.urlopen(req, context=ctx, timeout=30) as resp:
                content = resp.read()
                expect_eq(resp.status, 200, f"{label} 下载 status")
                expect_eq(hashlib.sha256(content).hexdigest(), expected_hash, f"{label} 下载 hash")
                expect_eq(resp.headers.get("X-Feedstock-Content-Hash"), expected_hash, f"{label} 下载头 hash")
                expect_eq(content, expected_bytes, f"{label} 下载字节")

        fetch_and_download("fixture/hello.txt", fixture.read_bytes(), fixture_hash, "fixture")
        fetch_and_download("host-note.md", host_file.read_bytes(), host_hash, "host-note")
        ok("ingest、检索、ticket 与直连下载校验通过")

        log("升级路径：同目录重跑安装器并验证 data/ 保留与旧 skills 清理")
        for rel in ("skills/legacy", "data/skills/legacy"):
            d = connector_install / rel
            d.mkdir(parents=True, exist_ok=True)
            (d / "SKILL.md").write_text("legacy skill\n", encoding="utf-8")
        upgrade_rels = [
            "data/connector.json", "data/secrets/pat.txt", "data/secrets/ca.crt", "data/secrets/tls.crt",
            f"data/storage/blobs/sha256/{fixture_hash}", f"data/storage/blobs/sha256/{host_hash}",
        ]
        before = data_marker(connector_install, upgrade_rels)
        installed_at = H.env_get(connector_install / "install.env", "INSTALLED_AT")
        upgrade_proc = run_connector_installer("connector:upgrade", connector_install, port=args.connector_port,
                                               cli_dir_arg=None, setup_args=[])
        assert_rc(upgrade_proc, 0, "连接器容器升级")
        uout = (upgrade_proc.stdout or "") + "\n" + (upgrade_proc.stderr or "")
        expect("安装完成" in uout, "升级输出未显示完成摘要")
        expect("数据目录" in uout, "升级输出未说明数据目录")
        expect_eq(data_marker(connector_install, upgrade_rels), before, "升级后 data/ 与存储应保留")
        expect(not (connector_install / "skills").exists(), "升级后旧 skills/ 应清理")
        expect(not (connector_data / "skills").exists(), "升级后 data/skills 应清理")
        state = H.load_env_file(connector_install / "install.env")
        expect_eq(state.get("INSTALLED_AT"), installed_at, "升级应保留 INSTALLED_AT")
        expect_eq(state.get("INSTALL_KIND"), "container", "升级后 INSTALL_KIND")
        expect_eq(state.get("SOURCE_VERSION"), head_version, "升级后 SOURCE_VERSION")
        expect_eq(state.get("GLOBAL_CLI_PATH"), str(cli_path), "升级未显式 --cli-dir 时应保留全局 CLI 位置")
        expect(cli_path.is_file() and os.access(cli_path, os.X_OK), "升级后全局 CLI 应仍在原位置且可执行")
        expect_eq(pointer_path.read_text(encoding="utf-8").strip(), str(connector_install), "升级后当前指针仍指向本实例")
        wait_cli_state(install_dir=connector_install, want_state="running", want_online=True)
        _, after_upgrade = cli_json(["status", "--json"], label="connector:status-after-upgrade")
        check_status(after_upgrade, install_dir=connector_install, process_state="running", online=True, center_url=center_url)
        container_after_upgrade = container_id(connector_project, "connector")
        expect(bool(container_after_upgrade), "升级后连接器容器应运行")
        expect_eq(container_mounts(connector_project, "connector"), ["/data"], "升级后容器挂载应仍只有 /data")
        search_project(alice, project_name)
        detail = project_detail(alice, project_id)
        files = {f.get("path"): f for f in (detail.get("files") or [])}
        expect_eq(files["host-note.md"].get("content_hash"), host_hash, "升级后 host-note hash 应保留")
        capture("connector:install-info.txt", (connector_install / "install-info.txt").read_text(encoding="utf-8", errors="replace"))
        capture("connector:install.env", (connector_install / "install.env").read_text(encoding="utf-8", errors="replace"))
        ok("升级后 data/、连接器身份、检索与旧 skills 清理通过")

        log("卸载：非交互拒绝、指针指向其他实例时保护 CLI/指针、--purge-data --yes 彻底清理")
        # 1) 非交互未传 --yes：拒绝且不修改任何文件/容器
        refuse = run_cli(["--home", str(connector_install), "uninstall"], label="connector:uninstall-no-yes")
        assert_rc(refuse, 2, "非交互卸载未 --yes")
        rout = (refuse.stdout or "") + (refuse.stderr or "")
        expect("--yes" in rout, "拒绝卸载提示应说明 --yes")
        for rel in ("app", "connector.sh", "install.env", "data/connector.json"):
            expect((connector_install / rel).exists(), f"拒绝卸载后不应删除 {rel}")
        expect_eq(pointer_path.read_text(encoding="utf-8").strip(), str(connector_install), "拒绝卸载不应修改指针")
        expect(bool(container_id(connector_project, "connector")), "拒绝卸载不应停止容器")
        # 2) 模拟当前指针指向其他实例：默认卸载保留 data/、全局 CLI 与指针
        other_dir = work / "other-instance"
        other_dir.mkdir(parents=True, exist_ok=True)
        os.chmod(other_dir, 0o700)
        os.chmod(pointer_path.parent, 0o700)
        pointer_path.write_text(str(other_dir) + "\n", encoding="utf-8")
        os.chmod(pointer_path, 0o600)
        uninstall_default = run_cli(["--home", str(connector_install), "uninstall", "--yes"],
                                    label="connector:uninstall-default", timeout=300)
        assert_rc(uninstall_default, 0, "默认卸载（保留 data，指针指向其他实例）")
        dout = (uninstall_default.stdout or "") + (uninstall_default.stderr or "")
        expect("数据目录已保留" in dout, "默认卸载输出应说明数据保留")
        expect("保留全局 CLI" in dout, "指针指向其他实例时应说明保留全局 CLI/指针")
        for rel in ("app", "connector.sh", "install.env", "install-info.txt", "connector.env", "logs", ".run", "skills"):
            expect(not (connector_install / rel).exists(), f"默认卸载后应移除 {rel}")
        for rel in (
            "data/connector.json", "data/secrets/pat.txt", "data/secrets/tls.key",
            f"data/storage/blobs/sha256/{fixture_hash}", f"data/storage/blobs/sha256/{host_hash}",
        ):
            expect((connector_install / rel).exists(), f"默认卸载应保留 {rel}")
        expect(cli_path.is_file(), "指针指向其他实例时默认卸载不应删除全局 CLI")
        expect_eq(pointer_path.read_text(encoding="utf-8").strip(), str(other_dir),
                  "指针指向其他实例时默认卸载不应删除/修改当前指针")
        expect_eq(container_id(connector_project, "connector"), "", "卸载应停止并移除连接器容器")
        expect(other_dir.is_dir(), "卸载不应删除其他实例目录")

        # 3) 从保留的 data/ 重装（复用已有连接器/PAT/证书），验证数据与检索仍可用
        reinstall_args = [
            "--non-interactive",
            "--center-url", center_url,
            "--public-fetch-url", public_fetch_url,
            "--heartbeat-interval-ms", CONNECTOR_HEARTBEAT_MS,
            "--tls-cert-file", "/data/secrets/tls.crt",
            "--tls-key-file", "/data/secrets/tls.key",
        ]
        reinstall_proc = run_connector_installer("connector:reinstall-from-data", connector_install,
                                                 port=args.connector_port, cli_dir_arg=cli_dir,
                                                 setup_args=reinstall_args)
        assert_rc(reinstall_proc, 0, "从保留 data/ 重装")
        wait_cli_state(install_dir=connector_install, want_state="running", want_online=True)
        _, reinstalled = cli_json(["status", "--json"], label="connector:status-reinstalled")
        check_status(reinstalled, install_dir=connector_install, process_state="running", online=True, center_url=center_url)
        expect_eq(pointer_path.read_text(encoding="utf-8").strip(), str(connector_install),
                  "重装后当前指针应指向本实例")
        cfg_after = json.loads(connector_config.read_text(encoding="utf-8"))
        expect_eq(cfg_after.get("connector_id"), connector_id, "重装后 connector_id 应保留")
        expect_eq(data_marker(connector_install, upgrade_rels), before, "重装后 data/ 与存储应保留")
        search_project(alice, project_name)

        # 4) 指针指向自身：--purge-data --yes 彻底清理 data/、安装目录、全局 CLI 与指针
        uninstall_purge = run_cli(["--home", str(connector_install), "uninstall", "--purge-data", "--yes"],
                                  label="connector:uninstall-purge", timeout=300)
        assert_rc(uninstall_purge, 0, "卸载 --purge-data --yes")
        pout = (uninstall_purge.stdout or "") + (uninstall_purge.stderr or "")
        expect("数据目录已删除" in pout, "--purge-data 卸载输出应说明数据删除")
        expect(not connector_install.exists(), "卸载 --purge-data 后安装目录应移除")
        expect(not cli_path.exists(), "指针指向自身卸载后应移除全局 CLI")
        expect(not pointer_path.exists(), "指针指向自身卸载后应移除当前指针")
        expect(other_dir.is_dir(), "卸载不应删除其他实例目录")
        expect_eq(container_id(connector_project, "connector"), "", "彻底卸载后不应残留连接器容器")
        # 5) 安装后采集的 connector.json 合法包含自身连接器凭据、不含 PAT/私钥/原文标记。
        expect(bool(connector_credential) and connector_credential in connector_cfg_text,
               "connector.json 应包含自身连接器凭据")
        expect("fspat_" not in connector_cfg_text, "connector.json 不应包含 PAT")
        expect("PRIVATE KEY" not in connector_cfg_text, "connector.json 不应包含私钥")
        expect(fixture_marker not in connector_cfg_text and host_marker not in connector_cfg_text,
               "connector.json 不应包含原文标记")
        ok("卸载语义、其他实例保护与 --purge-data 清理通过")

        # 敏感扫描：所有采集输出、日志、安装信息与 connector.json（例外允许自身 fsc_ 凭据）。
        total: dict[str, int] = {}
        per_label: dict[str, dict[str, int]] = {}
        for label, text, mode in captures:
            if mode == "connector_json":
                sm = {k: v for k, v in secrets.items() if k != "connector_credentials"}
                pats = H.PATTERNS_CONNECTOR_JSON
            else:
                sm = secrets
                pats = H.PATTERNS_DEFAULT
            counts = H.scan_text(text, sm, pats)
            if counts:
                per_label[label] = counts
                for k, v in counts.items():
                    total[k] = total.get(k, 0) + v
        if total:
            lines = H.format_scan_counts(total)
            sample = sorted(per_label.keys())[:8]
            raise AssertionError("敏感扫描命中（仅类别/数量）：\n" + "\n".join(lines) + f"\n命中目标示例: {sample}")
        print(f"  敏感扫描: {len(captures)} 个目标 / {sum(len(v) for v in secrets.values())} 条已知秘密 / "
              f"{len(H.TOKEN_PATTERNS)} 类兜底模式 → 0 命中", flush=True)
        ok("敏感扫描通过（输出/日志/安装信息无秘密）")

        success = True
        print("\n离线安装/更新包验证通过", flush=True)
        return 0
    finally:
        if not args.keep_work and not success:
            log("验证失败，尝试清理临时资源")
        if not args.keep_work:
            if (connector_install / "connector.sh").is_file() and (connector_install / "install.env").is_file():
                subprocess.run(
                    ["bash", str(connector_install / "connector.sh"), "uninstall", "--purge-data", "--yes"],
                    env=conn_env(), stdin=subprocess.DEVNULL, capture_output=True, text=True, timeout=180,
                )
            stop_connector_process()
            cleanup_connector_project()
            if (center_install / "center.sh").is_file():
                run(["bash", str(center_install / "center.sh"), "down", "--volumes"], check=False)
            for image in project_images:
                run(["docker", "image", "rm", "-f", image], check=False)
            shutil.rmtree(work, ignore_errors=True)
            log("临时资源已清理")
        else:
            print(f"保留工作目录: {work}", flush=True)
            print(f"中心安装目录: {center_install}", flush=True)
            print(f"连接器安装目录: {connector_install}", flush=True)


if __name__ == "__main__":
    try:
        sys.exit(main())
    except AssertionError as exc:
        print(f"FAIL: {exc}", file=sys.stderr)
        sys.exit(1)
    except FatalError as exc:
        print(f"ERROR: {exc}", file=sys.stderr)
        sys.exit(1)
