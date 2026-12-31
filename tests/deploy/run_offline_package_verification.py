#!/usr/bin/env python3
"""Linux 离线运维安装/更新包端到端验证。

流程：
  1. 用 scripts/package-center-offline.sh 与 scripts/package-connector-container.sh 从 HEAD 生成离线包；
  2. 解压并检查中心/连接器容器包内容（连接器包 11 文件：薄 connector.sh、两 Go 二进制、Compose、镜像、
     RELEASE-INFO/SHA256SUMS，无 skills/源码/旧 helper；package-info contents；运行镜像无 Node/npm、非 root）；
  3. 在临时安装目录安装中心（离线镜像、自签部署 CA、启用连接器证书签发）；
  4. 创建数据源用户 alice，用隔离 HOME/XDG/CLI 目录安装容器化连接器（setup 在一次性容器内执行、
     自动签发证书、host 网络、自定义 `--mcp-port`），验证 app/bin 两二进制、install.env/Go 全局 CLI 与
     agent CLI/当前指针/容器挂载；非交互安装显式跳过宿主系统信任（`--no-trust-system-ca` /
     `CONNECTOR_INSTALL_TRUST_CA=0`），升级/fake root 已信任/reinstall 分支安全验证信任状态；
  5. 经全局 CLI（任意目录 PATH 调用）验证 status/info --json、online 三态、start/stop/restart/logs；验证
     agent CLI `--help`/`--version`/`guide`/`validate`/`ingest`/`download`（仅 `--work-root` 选择工作根、
     输出不含自身凭据、旧二进制不存在）；
  6. 本地 MCP 实栈：HTTP 回环 `http://127.0.0.1:<mcp_port>/mcp` 的 initialize/tools/list（与 spec/mcp
     精确一致、五工具=3 中心+2 本地只读、无下载工具、instructions 指引 feedstock 数据接入/agent CLI）、
     本地 guide 原始 Markdown 最小包络、工作根最小 JSON 返回宿主数据目录（非 `/data`）且不调用中心、
     容器 `FEEDSTOCK_CONNECTOR_WORK_ROOT` 环境变量注入、无/错 PAT 401、Origin/方法/媒体类型/协议版本拒绝、
     Host 白名单、MCP 端口不提供 `/v1/*`/`/health`、旧 HTTPS `/mcp` 404、仅回环监听（host 网络容器；宿主
     可访问 MCP HTTP、无额外端口映射）；PAT 缺失 503 与轮换即时生效；`mcp config` `--client`（HTTP URL）
     可直接粘贴并以其 url/headers 驱动 `/mcp`、`--json` 字段/离线（停止时）/人读敏感提示/--home/未 setup；
     `ca download`（实例/中心获取、--out/--force/--json）与 `ca trust`（非 TTY 退出 2、fake root 已信任/
     失败退出 1+手工命令、--home/未配置实例、连接器停止时可用、容器不启动）；
  7. 经 agent CLI `--work-root <宿主数据目录> ingest`（`/data` 路径、宿主绝对/相对 local_disk_path、多文件/
     重名；`validate` 无工作根时 `/data` 仅给非阻断提示、带容器工作根时映射核对 hash；宿主文件复制到
     `.ingest-tmp` 并改写请求、原请求不变、成功后清理、无 `storage/locks`、无宿主源文件挂载/`--direct`）→
     检索 → ticket → 直连下载；MCP 搜索/详情/访问申请错误映射与溯源；`feedstock-connector-agent --work-root
     download` 真实取数（宿主侧原子落盘、不创建已退役的 `.download-tmp`；`--force`/已存在/目录/错误文件/未运行）；
  8. 同目录重跑安装器升级：data/ 与 INSTALLED_AT 保留、旧 skills/.download-tmp 残留清理、服务/检索/MCP 恢复；
  9. 卸载：非交互无 --yes 拒绝；指针指向其他实例时默认卸载保留 data/、全局 CLI 与指针；
     从保留数据重装后 `uninstall --purge-data --yes` 彻底清理数据/CLI/指针；
 10. 敏感扫描：安装/升级/CLI/agent CLI/ingest/download/MCP/卸载输出、安装日志、install-info/install.env、
     connector.json（允许自身连接器凭据）与容器日志不含密码、PAT、连接器凭据、ticket、私钥与原文标记；
     agent CLI 输出另做自身凭据/配置/旧命令泄漏扫描；`mcp config` 输出按设计含 PAT，单独判定且不写入日志文件；
 11. 默认清理临时容器、项目镜像、数据目录与工作目录。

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
import mcp_checks as M  # noqa: E402
from e2e_common import (  # noqa: E402
    AGENT_OWN_FORBIDDEN_RE,
    OLD_CONNECTOR_BINS,
    Client,
    FatalError,
    expect,
    expect_eq,
    expect_status,
)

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
    "pat_file", "center_url", "control_entry", "source_version", "mcp_url",
]
DOWNLOAD_JSON_FIELDS = ["file_id", "project_id", "path", "bytes", "sha256", "content_hash"]
CONNECTOR_PACKAGE_FILES = {
    line.strip()
    for line in (ROOT / "scripts" / "connector-container-package-files.txt").read_text(encoding="utf-8").splitlines()
    if line.strip() and not line.lstrip().startswith("#")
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
    # 不继承外部宿主信任/端口覆盖变量；需要时由测试显式注入 fake root/fake sudo。
    for k in ("CONNECTOR_CA_TRUST_ROOT", "CONNECTOR_CA_TRUST_EUID", "CONNECTOR_INSTALL_TRUST_CA",
              "CENTER_INSTALL_TRUST_CA", "CONNECTOR_MCP_PORT"):
        env.pop(k, None)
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


def https_get(url: str, ca_path: Path, *, method: str = "GET",
              headers: dict[str, str] | None = None) -> tuple[int, dict, bytes]:
    """用部署 CA 做 TLS 校验的简单 HTTP 请求（用于中心 Web/静态资源断言）。"""
    ctx = ssl.create_default_context(cafile=str(ca_path))
    req = urllib.request.Request(url, method=method, headers=headers or {})
    try:
        with urllib.request.urlopen(req, context=ctx, timeout=15) as resp:
            return resp.status, {k.lower(): v for k, v in resp.headers.items()}, resp.read()
    except urllib.error.HTTPError as e:
        return e.code, {k.lower(): v for k, v in e.headers.items()}, e.read()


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
    parser.add_argument("--mcp-port", type=int, default=9665,
                        help="自定义 MCP HTTP 回环端口（默认 9665；须空闲且不同于中心/连接器端口）")
    parser.add_argument("--work-dir", type=Path, default=None)
    args = parser.parse_args()

    if args.center_port in RESERVED_PORTS or args.connector_port in RESERVED_PORTS:
        raise FatalError("中心/连接器端口为保留端口，请改用其他端口")
    if args.center_port == args.connector_port:
        raise FatalError("中心端口与连接器端口不能相同")
    if args.mcp_port in (args.center_port, args.connector_port, args.connector_port + 1):
        raise FatalError("MCP 端口须为与中心/连接器端口不同的自定义空闲端口（默认 9665）")
    for _p, _name in ((args.center_port, "中心"), (args.connector_port, "连接器"), (args.mcp_port, "MCP")):
        if not H.port_is_free(_p):
            raise FatalError(f"{_name}目标端口 {_p} 已被占用，请改用空闲端口")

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
            "CONNECTOR_CA_TRUST_ROOT", "CONNECTOR_CA_TRUST_EUID", "CONNECTOR_INSTALL_TRUST_CA",
            "CONNECTOR_MCP_PORT", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME",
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
    agent_captures: list[tuple[str, str]] = []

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

    def run_agent(agent_args: list[str], *, label: str, timeout: float = 300,
                  cwd: Path | None = None, capture_output: bool = True,
                  overrides: dict[str, str] | None = None) -> subprocess.CompletedProcess:
        """通过 PATH 运行宿主机 agent CLI（隔离 HOME/XDG/CLI，清空旧直跑凭据环境变量）。"""
        proc = run(["feedstock-connector-agent", *agent_args], cwd=cwd or cwd_elsewhere, timeout=timeout,
                   check=False, env=conn_env(overrides))
        combined = f"$ feedstock-connector-agent {' '.join(agent_args)}\n--- stdout ---\n{proc.stdout}\n--- stderr ---\n{proc.stderr}\n"
        if capture_output:
            capture_proc(label, proc)
        agent_captures.append((label, combined))
        return proc

    def agent_forbidden_paths(root: Path | None = None) -> list[str]:
        roots = [connector_data] if root is None else [root]
        paths = [str(connector_config), str(connector_secrets)]
        for r in roots:
            paths += [str(r), str(r / "secrets")]
        return paths

    def assert_agent_output_clean(label: str, proc: subprocess.CompletedProcess, *,
                                  root: Path | None = None) -> None:
        """agent CLI 输出不得含自身凭据/配置/秘密路径/旧命令/旧二进制，也不得含已知业务秘密或原文。"""
        text = (proc.stdout or "") + "\n" + (proc.stderr or "")
        expect(text.strip() != "", f"{label}: agent CLI 输出为空")
        m = AGENT_OWN_FORBIDDEN_RE.search(text)
        expect(not m, f"{label}: agent CLI 输出泄露自身凭据/配置/旧命令内容（模式 {m.group(0) if m else ''!r}）")
        for p in agent_forbidden_paths(root):
            expect(p not in text, f"{label}: agent CLI 输出不应回显工作根/配置/秘密路径")
        counts = H.scan_text(text, secrets, H.PATTERNS_DEFAULT)
        expect(not counts, f"{label}: agent CLI 输出命中已知秘密/模式类别: {sorted(counts)}")

    def run_connector_installer(label: str, install_dir: Path, *, port: int, cli_dir_arg: Path | None,
                                setup_args: list[str], timeout: float = 600,
                                mcp_port: int | None = None, trust: str = "no",
                                env_overrides: dict[str, str] | None = None) -> subprocess.CompletedProcess:
        cmd = [
            "bash", str(connector_pkg / "install-connector.sh"), "--non-interactive",
            "--install-dir", str(install_dir), "--port", str(port),
            "--project-name", connector_project,
        ]
        if mcp_port is not None:
            cmd += ["--mcp-port", str(mcp_port)]
        if trust == "no":
            cmd += ["--no-trust-system-ca"]
        elif trust == "yes":
            cmd += ["--trust-system-ca"]
        if cli_dir_arg is not None:
            cmd += ["--cli-dir", str(cli_dir_arg)]
        if setup_args:
            cmd += ["--", *setup_args]
        overrides = dict(env_overrides or {})
        if trust == "env0":
            overrides["CONNECTOR_INSTALL_TRUST_CA"] = "0"
        proc = run(cmd, cwd=connector_pkg, timeout=timeout, check=False, env=conn_env(overrides))
        capture_proc(label, proc)
        return proc

    def assert_rc(proc: subprocess.CompletedProcess, want: int, label: str) -> None:
        if proc.returncode != want:
            tail = last_lines((proc.stdout or "") + "\n" + (proc.stderr or ""), 20)
            raise AssertionError(f"{label}: 期望 rc={want}，实际 rc={proc.returncode}\n{H.redact(tail)}")

    def run_mcp_config(cli_args: list[str], *, label: str, prefix: list[str] | None = None,
                       overrides: dict[str, str] | None = None) -> subprocess.CompletedProcess:
        """运行 `mcp config`：输出按设计含 PAT，标记为 mcp_config（扫描时仅排除 PAT，不写入任何文件）。"""
        proc = run_cli([*(prefix or []), *cli_args], label=label, overrides=overrides, capture_output=False)
        capture(label, f"$ {label}\n--- stdout ---\n{proc.stdout}\n--- stderr ---\n{proc.stderr}\n", mode="mcp_config")
        return proc

    def parse_mcp_config(label: str, proc: subprocess.CompletedProcess) -> dict:
        assert_rc(proc, 0, label)
        expect((proc.stderr or "").strip() == "", f"{label} stderr 应为空（stdout 仅 JSON）")
        try:
            data = json.loads((proc.stdout or "").strip())
        except Exception as exc:  # noqa: BLE001
            raise AssertionError(f"{label} 输出不是合法 JSON（{type(exc).__name__}）")
        expect(isinstance(data, dict), f"{label} 输出不是 JSON 对象")
        return data

    def mcp_probe(pat: str, *, label: str = "container") -> M.McpProbe:
        """本地 MCP HTTP 回环客户端（容器 host 网络：宿主 127.0.0.1 直达容器内 MCP 监听）。"""
        return M.McpProbe(f"http://127.0.0.1:{args.mcp_port}/mcp", pat, None, label=label)

    def capture_connector_logs(label: str, lines: int = 200) -> str:
        proc = run_cli(["logs", "--lines", str(lines)], label=label, timeout=120)
        assert_rc(proc, 0, label)
        return (proc.stdout or "") + "\n" + (proc.stderr or "")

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
        expect_eq(data.get("mcp_url"), f"http://127.0.0.1:{args.mcp_port}/mcp", "info mcp_url")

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
        """兜底停止连接器：校验 /proc/<pid>/cmdline 属于本安装的 Go serve 进程后终止（独立包才有 pid 文件）。"""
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
        if "feedstock-connector" not in cmdline or " serve " not in f" {cmdline} ":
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
    alice_user_id = ""
    project_name = ""
    fixture_hash = ""
    host_hash = ""
    mcp_spec = M.load_mcp_spec(ROOT)
    connector_app_version = M.connector_package_version(ROOT)
    center_app_version = (ROOT / "src" / "cmd" / "center" / "VERSION").read_text(encoding="utf-8").strip()
    center_release_version = f"{center_app_version}-{head_version}"
    connector_release_version = f"{connector_app_version}-{head_version}"
    uniq_tag = uuid.uuid4().hex[:8]
    mcp_q_token = f"MCPQ-{uuid.uuid4().hex[:8].upper()}"
    mcp_tag_token = f"MCPTAG-{uuid.uuid4().hex[:8].upper()}"
    mcp_purpose_token = f"MCPPURPOSE-{uuid.uuid4().hex[:8].upper()}"
    mcp_report: dict = {}
    download_report: dict = {}
    mcp_config_report: dict = {}
    ca_report: dict = {}
    try:
        log(f"检查离线包（HEAD {head_version}；当前版本已有包/镜像则复用）")
        build_args = ["--rebuild"] if args.rebuild else []
        run(["bash", "scripts/package-center-offline.sh", *build_args])
        run(["bash", "scripts/package-connector-container.sh", *build_args])
        center_tar = existing_package(ROOT / "tmp" / "center-package-offline", "feedstock-center", center_release_version)
        connector_tar = existing_package(ROOT / "tmp" / "connector-container-package", "feedstock-connector", connector_release_version)
        expect(center_tar.is_file(), f"中心离线包不存在: {center_tar}")
        expect(connector_tar.is_file(), f"连接器容器包不存在: {connector_tar}")
        center_pkg = extract(center_tar, work / "extract" / "center")
        connector_pkg = extract(connector_tar, work / "extract" / "connector")
        expect((center_pkg / "images" / "manifest.env").is_file(), "中心离线包缺少 images/manifest.env")
        center_images = H.load_env_file(center_pkg / "images" / "manifest.env")
        expect((center_pkg / "images" / "db.tar").is_file(), "中心离线包缺少自部署数据库镜像 images/db.tar")
        expect(bool(center_images.get("IMAGE_DB_NAME")), "中心离线包 images/manifest.env 缺少 IMAGE_DB_NAME")
        expect_eq(center_images.get("IMAGE_DB_NAME"), "feedstock-postgres:pg16", "中心离线包数据库镜像稳定标签")
        expect_eq(center_images.get("IMAGE_DB_FILE"), "images/db.tar", "中心离线包 IMAGE_DB_FILE")
        expect((connector_pkg / "images" / "manifest.env").is_file(), "连接器容器包缺少 images/manifest.env")
        expect(not (center_pkg / "src").exists() and not (center_pkg / "web").exists(),
               "中心离线包不应包含源码/构建文件（src/、web/）")
        expect(not (center_pkg / "go.mod").exists(), "中心离线包不应包含 go.mod")
        expect((center_pkg / "docs" / "center-install.md").is_file(), "中心离线包缺少安装文档")

        # 容器包内容：11 文件（Linux 独立包 8 文件 + Compose + images/manifest.env + images/connector.tar）；
        # 无 skills/源码/旧 helper/实现文档。
        actual_files = {str(p.relative_to(connector_pkg)) for p in connector_pkg.rglob("*") if p.is_file()}
        expected_container_files = set(H.LINUX_STANDALONE_FILES) | set(H.CONTAINER_PACKAGE_EXTRA)
        expect_eq(CONNECTOR_PACKAGE_FILES, expected_container_files,
                  "scripts/connector-container-package-files.txt 与目标容器包清单一致")
        expect_eq(len(CONNECTOR_PACKAGE_FILES), 11, "目标容器包文件数应为 11")
        expect_eq(actual_files, CONNECTOR_PACKAGE_FILES, "连接器容器包文件清单（11 文件）")
        for name in ("install-connector.sh", "connector.sh", "feedstock-connector", "feedstock-connector-agent"):
            expect(os.access(connector_pkg / name, os.X_OK), f"连接器容器包内 {name} 应可执行")
        for old_bin in (*OLD_CONNECTOR_BINS, "feedstock-connector-download.exe", "feedstock-connector-ingest.exe"):
            expect(not any(f.endswith(old_bin) for f in actual_files), f"连接器容器包不应包含旧二进制 {old_bin}")
        # 容器 Compose 必须注入宿主工作根（容器内 /data 的宿主映射）。
        compose_text = (connector_pkg / "docker" / "connector-compose.yaml").read_text(encoding="utf-8")
        for token in ("FEEDSTOCK_CONNECTOR_WORK_ROOT=${CONNECTOR_DATA_DIR}", "CONNECTOR_DATA_DIR:?CONNECTOR_DATA_DIR 未设置}:/data"):
            expect(token in compose_text, f"容器包 docker/connector-compose.yaml 缺少 {token!r}")
        for old in ("skills", "docs", "src", "tests", "test", "connector-control.sh", "connector-cli.sh",
                    "connector-cli-install.sh", "connector-ca-trust.sh", "BUILD-INFO.json", "package.json",
                    "install-connector-standalone.sh"):
            expect(not (connector_pkg / old).exists(), f"连接器容器包不应包含旧/非交付内容 {old}")
        # 旧独立 MCP 资产已删除；容器包不再携带旧控制脚本（实例逻辑在 Go 二进制，connector.sh 仅薄引导）。
        for rel in ("src/mcp", "src/cmd/feedstock-mcp", "scripts/package-mcp.sh", "scripts/e2e-mcp.sh", "tests/mcp"):
            expect(not (ROOT / rel).exists(), f"旧独立 MCP 资产不应存在: {rel}")
        expect(not any("feedstock-mcp" in f or "mcp-server" in f for f in actual_files),
               "连接器容器包不应包含旧独立 MCP 文件")
        ctl_text = (connector_pkg / "connector.sh").read_text(encoding="utf-8")
        for token in ("FEEDSTOCK_CONNECTOR_CONTROL_ENTRY=1", "app/bin/feedstock-connector", "exec"):
            expect(token in ctl_text, f"容器包 connector.sh 薄入口缺少 {token!r}")
        for forbidden in (".ingest-tmp", ".download-tmp", "cmd_mcp", "cmd_download", "cmd_ca",
                          "connector-ca-trust.sh", "connector-control.sh"):
            expect(forbidden not in ctl_text, f"容器包 connector.sh 不应包含旧 shell 实现 {forbidden!r}")
        # 包内容门禁（两二进制/ELF/禁止项/SHA256SUMS/RELEASE-INFO/大小）与解压后 sha256sum 校验。
        pkg_gate = run(["python3", "scripts/check-connector-package.py", "--archive", str(connector_tar),
                        "--platform", "container", "--require-binaries", "--require-sha256sums"], check=False)
        assert_rc(pkg_gate, 0, "连接器容器包内容门禁")
        try:
            H.verify_sha256sums_dir(connector_pkg)
        except ValueError as exc:
            raise AssertionError(f"连接器容器包 SHA256SUMS 校验失败: {exc}")
        pinfo = load_package_info(ROOT / "tmp" / "connector-container-package" / "package-info.txt")
        expect_eq(pinfo.get("contents"), "installer-control-cli-and-image", "连接器容器包 package-info contents")
        expect_eq(pinfo.get("version"), connector_app_version, "连接器容器包 package-info version")
        expect_eq(pinfo.get("release_version"), connector_release_version, "连接器容器包 package-info release_version")
        expect_eq(pinfo.get("mode"), "container-offline-image", "连接器容器包 package-info mode")
        expect_eq(pinfo.get("image"), f"feedstock-connector:{connector_release_version}", "连接器容器包 package-info image")
        expect_eq(pinfo.get("image_tar_sha256"), H.sha256_file(connector_pkg / "images" / "connector.tar"),
                  "连接器容器包 package-info image_tar_sha256")
        for path in H.CONTAINER_PACKAGE_INPUT_PATHS:
            dirty = run(["git", "status", "--porcelain", "--", path], check=False).stdout.strip()
            expect(not dirty, f"容器包输入存在未提交修改（{path}）；请提交后重新构建离线包")
        center_info = H.load_env_file(center_pkg / "RELEASE-INFO")
        connector_info = H.load_env_file(connector_pkg / "RELEASE-INFO")
        center_version = center_info.get("version", "")
        connector_version = connector_info.get("version", "")
        expect(bool(center_version) and bool(connector_version), "发布包 RELEASE-INFO 缺少 version")
        expect_eq(center_version, center_app_version, "中心离线包应用版本与 VERSION 一致")
        expect_eq(connector_version, connector_app_version, "连接器容器包应用版本与 VERSION 一致")
        expect_eq(center_info.get("release_version"), center_release_version, "中心离线包发布版本与当前 HEAD 匹配")
        expect_eq(connector_info.get("release_version"), connector_release_version, "连接器容器包发布版本与当前 HEAD 匹配")
        project_version = (ROOT / "VERSION").read_text(encoding="utf-8").strip()
        try:
            H.validate_release_info(
                connector_info, pattern="container", platform=f"linux-{host_arch()}",
                app_version=connector_app_version, project_version=project_version,
                image=f"feedstock-connector:{connector_release_version}",
            )
        except ValueError as exc:
            raise AssertionError(f"连接器容器包 RELEASE-INFO 校验失败: {exc}")
        connector_manifest = H.load_env_file(connector_pkg / "images" / "manifest.env")
        for key in ("IMAGE_FORMAT", "IMAGE_ARCH", "IMAGE_CONNECTOR_NAME", "IMAGE_CONNECTOR_FILE"):
            expect(bool(connector_manifest.get(key)), f"连接器容器包 images/manifest.env 缺少 {key}")
        expect_eq(connector_manifest.get("IMAGE_ARCH"), f"linux/{host_arch()}", "连接器镜像清单架构")
        expect_eq(connector_manifest.get("IMAGE_CONNECTOR_NAME"), f"feedstock-connector:{connector_release_version}",
                  "连接器镜像清单名称")
        expect_eq(connector_manifest.get("IMAGE_CONNECTOR_FILE"), "images/connector.tar", "连接器镜像清单文件")
        expect_eq(center_info.get("image_db"), center_images.get("IMAGE_DB_NAME"), "中心离线包 RELEASE-INFO 数据库镜像")
        expect_eq(center_info.get("pattern"), "offline-images", "中心离线包 RELEASE-INFO pattern")
        expect_eq(center_info.get("image_center"), center_images.get("IMAGE_CENTER_NAME"), "中心离线包 RELEASE-INFO 中心镜像")
        expect_eq(center_info.get("image_embedding"), center_images.get("IMAGE_EMBEDDING_NAME"), "中心离线包 RELEASE-INFO embedding 镜像")
        # 连接器运行镜像：Go 两二进制、非 root、CA 证书、无 Node/npm、直接二进制 entrypoint、无源码/外置资源。
        c_image = f"feedstock-connector:{connector_release_version}"
        c_user = run(["docker", "image", "inspect", "-f", "{{.Config.User}}", c_image]).stdout.strip()
        expect_eq(c_user, "10001:10001", "连接器运行镜像默认用户")
        c_ep = run(["docker", "image", "inspect", "-f", "{{json .Config.Entrypoint}}", c_image]).stdout.strip()
        expect_eq(c_ep, '["/app/bin/feedstock-connector"]', "连接器运行镜像 entrypoint")
        c_cmd = run(["docker", "image", "inspect", "-f", "{{json .Config.Cmd}}", c_image]).stdout.strip()
        expect_eq(c_cmd, '["serve","--config","/data/connector.json"]', "连接器运行镜像 CMD")
        connector_minimal_cmd = (
            "if command -v node >/dev/null 2>&1; then exit 1; fi; "
            "if command -v npm >/dev/null 2>&1; then exit 1; fi; "
            "test -x /app/bin/feedstock-connector && test -x /app/bin/feedstock-connector-agent && "
            "test ! -e /app/bin/feedstock-connector-download && test ! -e /app/bin/feedstock-connector-ingest && "
            "test -s /etc/ssl/certs/ca-certificates.crt && "
            "test \"$(id -u)\" != \"0\" && test ! -d /app/src && test ! -d /app/dist"
        )
        assert_rc(run(["docker", "run", "--rm", "--network", "none", "--entrypoint", "sh", c_image,
                       "-c", connector_minimal_cmd], check=False), 0,
                  "连接器运行镜像应无 Node/npm、含两二进制与 CA 证书、无旧二进制、非 root 且无源码")
        ok("连接器容器包布局/门禁/RELEASE-INFO/SHA256SUMS 与镜像（无 Node/非 root/两二进制）通过")
        project_images = [
            f"{center_project}-center:{center_release_version}",
            f"{center_project}-embedding:{center_release_version}",
            f"{connector_project}-connector:{connector_release_version}",
        ]
        ok(f"离线包就绪：中心 {center_tar.name}，连接器 {connector_tar.name}")

        log("安装中心（离线镜像、自签部署 CA、启用连接器证书签发）")
        c_install = run(["bash", str(center_pkg / "install-center.sh"), "--non-interactive",
                         "--install-dir", str(center_install), "--host", "127.0.0.1", "--port", str(args.center_port),
                         "--project-name", center_project, "--tls-mode", "self-signed", "--issuance", "on",
                         "--no-trust-system-ca"],
                        timeout=1500, check=False)
        capture_proc("center:install", c_install)
        assert_rc(c_install, 0, "中心安装")
        c_out = (c_install.stdout or "") + "\n" + (c_install.stderr or "")
        expect("系统信任" in c_out and "跳过" in c_out, "中心安装输出应说明系统信任已跳过（--no-trust-system-ca）")
        center_state = H.load_env_file(center_install / "install.env")
        expect_eq(center_state.get("CA_TRUST_STATE"), "skipped", "中心离线安装 CA_TRUST_STATE")
        expect_eq(center_state.get("IMAGE_SOURCE"), "package", "中心离线安装 IMAGE_SOURCE 应为 package")
        expect("deploy-ca.crt" in center_state.get("CA_TRUST_STORE", ""), "中心离线安装 CA_TRUST_STORE")
        expect("CA_TRUST_INSTALLED" not in center_state and "CA_TRUST_FILE" not in center_state, "中心离线安装不应再写旧信任字段")
        center_env_data = H.load_env_file(center_install / "center.env")
        expect_eq(center_env_data.get("DB_IMAGE"), center_images.get("IMAGE_DB_NAME"), "中心离线安装 center.env DB_IMAGE")
        db_cid = container_id(center_project, "db")
        db_published = run(["docker", "port", db_cid], check=False).stdout.strip()
        expect_eq(db_published, "", "中心 db 容器不应发布宿主机端口（避免端口冲突）")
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
        # 中心运行镜像验收：无 Node/外置 Web/源码，Web 由嵌入资源提供。
        c_image = f"{center_project}-center:{center_release_version}"
        c_user = run(["docker", "image", "inspect", "-f", "{{.Config.User}}", c_image]).stdout.strip()
        expect_eq(c_user, "10001:10001", "中心运行镜像默认用户")
        c_ep = run(["docker", "image", "inspect", "-f", "{{json .Config.Entrypoint}}", c_image]).stdout.strip()
        expect_eq(c_ep, '["/usr/local/bin/feedstock-center"]', "中心运行镜像 entrypoint")
        minimal_cmd = (
            "if command -v node >/dev/null 2>&1; then exit 1; fi; "
            "if command -v npm >/dev/null 2>&1; then exit 1; fi; "
            "test ! -e /app/web/dist && test ! -e /app/src && test -s /etc/ssl/certs/ca-certificates.crt"
        )
        for label, cmd in (
            ("镜像", ["docker", "run", "--rm", "--network", "none", "--entrypoint", "sh", c_image, "-c", minimal_cmd]),
            ("容器", ["docker", "exec", center_cid, "sh", "-c", minimal_cmd]),
        ):
            assert_rc(run(cmd, check=False), 0, f"中心离线{label}应无 Node/外置 Web/源码且含 CA 证书")
        web_status, web_hdrs, web_html_raw = https_get(center_url + "/", ca_path, headers={"Accept": "text/html"})
        expect_eq(web_status, 200, "中心首页 GET /")
        web_html = web_html_raw.decode("utf-8", "replace")
        web_m = re.search(r"/assets/index-[A-Za-z0-9_-]+\.js", web_html)
        expect(web_m is not None, "中心首页未引用 /assets/index-*.js（Web 未内嵌）")
        expect("no-cache" in (web_hdrs.get("cache-control") or "").lower(), "中心首页 Cache-Control 应含 no-cache")
        js_status, js_hdrs, js_raw = https_get(center_url + web_m.group(0), ca_path)
        expect_eq(js_status, 200, f"中心嵌入 JS {web_m.group(0)}")
        expect("javascript" in (js_hdrs.get("content-type") or "").lower(), "中心嵌入 JS Content-Type 非 javascript")
        expect(bool(js_raw), "中心嵌入 JS 为空")
        spa_status, _, spa_raw = https_get(center_url + "/discover/projects/00000000-0000-0000-0000-000000000000", ca_path,
                                           headers={"Accept": "text/html"})
        expect_eq(spa_status, 200, "中心 SPA fallback")
        expect("/assets/index-" in spa_raw.decode("utf-8", "replace"), "中心 SPA fallback 未返回 index.html")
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
        alice_user_id = ((r.data or {}).get("user") or {}).get("user_id") or ""
        expect(bool(alice_user_id), "alice user_id 为空")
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
        public_fetch_origin = conn_url
        setup_args = [
            "--non-interactive",
            "--center-url", center_url, "--ca-fingerprint", ca_fp,
            "--username", "alice", "--password-file", "/data/alice.pw",
            "--new-password-file", "/data/alice-new.pw",
            "--public-fetch-origin", public_fetch_origin,
            "--heartbeat-interval-ms", CONNECTOR_HEARTBEAT_MS,
        ]
        install_proc = run_connector_installer("connector:install", connector_install, port=args.connector_port,
                                               cli_dir_arg=cli_dir, setup_args=setup_args,
                                               mcp_port=args.mcp_port, trust="no")
        assert_rc(install_proc, 0, "连接器容器安装")
        iout = (install_proc.stdout or "") + "\n" + (install_proc.stderr or "")
        expect("Setup 完成" in iout, "安装输出未显示 Setup 完成")
        expect("connector.json" in iout and "pat.txt" in iout, "安装输出未给出 connector.json/PAT 位置")
        expect("系统信任" in iout and "跳过" in iout, "容器安装输出应说明系统信任已跳过（--no-trust-system-ca）")
        expect("ca trust" in iout, "容器安装跳过系统信任时应提示可运行 feedstock-connector ca trust")
        expect(f"http://127.0.0.1:{args.mcp_port}/mcp" in iout, "容器安装输出应显示自定义 MCP 地址")

        # 布局、install.env、install-info、薄控制入口、无旧 helper/skills
        for rel, want_mode in (
            ("connector.sh", 0o755),
            ("connector.env", 0o600),
            ("install.env", 0o644),
            ("install-info.txt", 0o644),
            ("app/bin/feedstock-connector", 0o755),
            ("app/bin/feedstock-connector-agent", 0o755),
            ("app/docker/connector-compose.yaml", None),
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
        for name in ("feedstock-connector", "feedstock-connector-agent"):
            expect_eq(H.sha256_file(connector_install / "app" / "bin" / name),
                      H.sha256_file(connector_pkg / name), f"app/bin/{name} 应为包内二进制副本")
        for old_bin in OLD_CONNECTOR_BINS:
            expect(not (connector_install / "app" / "bin" / old_bin).exists(),
                   f"app/bin 不应安装旧二进制 {old_bin}")
        expect(os.access(connector_install / "connector.sh", os.X_OK), "connector.sh 不可执行")
        expect_eq(H.sha256_file(connector_install / "connector.sh"),
                  H.sha256_file(connector_pkg / "connector.sh"), "connector.sh 应为包内薄模板副本")
        ctl_text = (connector_install / "connector.sh").read_text(encoding="utf-8", errors="replace")
        for token in ("FEEDSTOCK_CONNECTOR_CONTROL_ENTRY=1", "app/bin/feedstock-connector", "exec"):
            expect(token in ctl_text, f"安装目录 connector.sh 薄入口缺少 {token!r}")
        for rel in ("skills", "data/skills", "app/docs", "app/dist", "app/runtime", "app/config.example.json",
                    "app/README.md", "connector-ca-trust.sh", "connector-control.sh", "connector-cli.sh",
                    "connector-cli-install.sh"):
            expect(not (connector_install / rel).exists(), f"连接器安装目录不应包含旧/非交付内容 {rel}")
        state = H.load_env_file(connector_install / "install.env")
        expect_eq(state.get("INSTALL_FORMAT"), "1", "install.env INSTALL_FORMAT")
        expect_eq(state.get("INSTALL_KIND"), "container", "install.env INSTALL_KIND")
        expect_eq(state.get("INSTALL_DIR"), str(connector_install), "install.env INSTALL_DIR")
        expect_eq(state.get("PROJECT_NAME"), connector_project, "install.env PROJECT_NAME")
        expect_eq(state.get("CONNECTOR_PORT"), str(args.connector_port), "install.env CONNECTOR_PORT")
        expect_eq(state.get("MCP_PORT"), str(args.mcp_port), "install.env MCP_PORT 应为自定义端口")
        expect_eq(state.get("CA_TRUST_STATE"), "skipped", "容器安装 install.env CA_TRUST_STATE")
        expect_eq(state.get("CONNECTOR_DATA_DIR"), str(connector_data), "install.env CONNECTOR_DATA_DIR")
        expect_eq(state.get("SOURCE_VERSION"), connector_release_version, "install.env SOURCE_VERSION")
        expect_eq(state.get("SOURCE_APP_VERSION"), connector_app_version, "install.env SOURCE_APP_VERSION")
        expect(bool(state.get("INSTALLED_AT")), "install.env 缺少 INSTALLED_AT")
        expect_eq(state.get("GLOBAL_CLI_PATH"), str(cli_path), "install.env GLOBAL_CLI_PATH")
        install_info_txt = (connector_install / "install-info.txt").read_text(encoding="utf-8", errors="replace")
        capture("connector:install-info.txt", install_info_txt)
        expect("container" in install_info_txt, "install-info.txt 未说明安装类型")
        expect(str(connector_install) in install_info_txt and str(cli_path) in install_info_txt,
               "install-info.txt 缺少安装目录/全局 CLI")
        expect("skills" not in install_info_txt and "技能" not in install_info_txt, "install-info.txt 不应提及技能目录")
        capture("connector:install.env", (connector_install / "install.env").read_text(encoding="utf-8", errors="replace"))
        # 全局 CLI 与当前指针（Go 两二进制：主 CLI + agent CLI；不再安装 shell marker 模板或旧 agent 工具）
        expect(cli_path.is_file(), "未安装全局 CLI")
        expect(os.access(cli_path, os.X_OK), "全局 CLI 不可执行")
        expect(cli_path.read_bytes()[:4] == b"\x7fELF", "全局 CLI 应为 Go ELF 二进制")
        agent_cli_path = cli_dir / "feedstock-connector-agent"
        expect(agent_cli_path.is_file() and os.access(agent_cli_path, os.X_OK),
               "CLI 目录缺少可执行 feedstock-connector-agent")
        expect_eq(H.sha256_file(agent_cli_path), H.sha256_file(connector_pkg / "feedstock-connector-agent"),
                  "CLI 目录 feedstock-connector-agent 应为包内二进制")
        for old_bin in OLD_CONNECTOR_BINS:
            expect(not (cli_dir / old_bin).exists(), f"CLI 目录不应再安装旧 agent 工具 {old_bin}")
            expect(shutil.which(old_bin, path=conn_env()["PATH"]) is None,
                   f"PATH 不应解析到旧 agent 工具 {old_bin}")
        expect_eq(shutil.which("feedstock-connector-agent", path=conn_env()["PATH"]), str(agent_cli_path),
                  "PATH 应解析到隔离 agent CLI")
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
        expect_eq(connector_cfg.get("listen_port"), args.connector_port, "connector.json listen_port")
        expect_eq(connector_cfg.get("mcp_listen_port"), args.mcp_port, "connector.json mcp_listen_port 应为自定义端口")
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
        for token in ("feedstock-connector", "feedstock-connector-agent", "status", "ingest", "uninstall",
                      "--home", "--json", "示例", "ca download", "ca trust"):
            expect(token in hout, f"全局 CLI 帮助缺少 {token}")
        expect("feedstock-connector-ingest" not in hout and "feedstock-connector-download" not in hout,
               "全局 CLI 帮助不应再出现旧 agent 工具")
        vp = run_cli(["--version"], label="connector:cli-version")
        vtxt = (vp.stdout or "").strip()
        expect(vtxt.startswith("feedstock-connector "), "全局 CLI --version 输出格式异常")
        expect(connector_release_version in vtxt, "全局 CLI --version 未包含发布版本")
        for bad in (["no-such-command"], ["status", "--bad-option"], ["start", "--bad"], ["ingest", "--help"],
                    ["download", "--help"]):
            bp = run_cli(bad, label="connector:cli-bad-" + "-".join(a.replace("--", "") for a in bad))
            assert_rc(bp, 2, f"全局 CLI 非法命令/参数: {' '.join(bad)}")
            bout = (bp.stdout or "") + (bp.stderr or "")
            expect("下一步" in bout or "feedstock-connector" in bout, "非法命令提示应给出下一步或命令")
            if bad[0] in ("ingest", "download"):
                expect("未知命令" in bout, f"主 CLI 不再提供 {bad[0]} 子命令（应提示未知命令）")

        # agent CLI：帮助/版本/guide/validate/ingest/download 帮助与用法边界（旧参数/旧工作根/旧二进制不可用）。
        ap = run_agent(["--help"], label="agent:help")
        assert_rc(ap, 0, "agent --help")
        ahelp = (ap.stdout or "") + (ap.stderr or "")
        for token in ("guide", "validate", "ingest", "download", "--work-root", "--request", "--project-id",
                      "--file-id", "--out", "--force", "--json", "--version"):
            expect(token in ahelp, f"agent --help 缺少 {token!r}")
        for forbidden in ("--config", "--pat-file", "--home", "ca trust",
                          "feedstock-connector-download", "feedstock-connector-ingest"):
            expect(forbidden not in ahelp, f"agent --help 不应出现 {forbidden!r}")
        assert_agent_output_clean("agent:help", ap)
        av = run_agent(["--version"], label="agent:version")
        assert_rc(av, 0, "agent --version")
        expect((av.stdout or "").strip().startswith("feedstock-connector-agent "), "agent --version 输出格式异常")
        expect(connector_release_version in (av.stdout or ""), "agent --version 未包含发布版本")
        assert_agent_output_clean("agent:version", av)
        gp = run_agent(["guide"], label="agent:guide")
        assert_rc(gp, 0, "agent guide")
        guide_src = (ROOT / "src" / "internal" / "agentguide" / "guide.md").read_text(encoding="utf-8")
        expect_eq(gp.stdout, guide_src, "agent guide 输出应与唯一指南源逐字节一致")
        expect("feedstock 数据接入" in (gp.stdout or ""), "agent guide 应提示 feedstock 数据接入")
        assert_agent_output_clean("agent:guide", gp)
        for cmd, tokens in (
            ("guide", ("--work-root",)),
            ("validate", ("--work-root", "--request", "预检")),
            ("ingest", ("--work-root", "--request", "容器", "接入临时目录")),
            ("download", ("--work-root", "--project-id", "--file-id", "--out", "--force", "--json")),
        ):
            cp = run_agent([cmd, "--help"], label=f"agent:help-{cmd}")
            assert_rc(cp, 0, f"agent {cmd} --help")
            ctext = (cp.stdout or "") + (cp.stderr or "")
            for token in tokens:
                expect(token in ctext, f"agent {cmd} --help 缺少 {token!r}")
            expect("--config" not in ctext and "--home" not in ctext, f"agent {cmd} --help 不应出现旧参数")
            assert_agent_output_clean(f"agent:help-{cmd}", cp)
        empty_req = work / "agent-usage-empty.json"
        empty_req.write_text("{}\n", encoding="utf-8")
        no_root = run_agent(["ingest", "--request", str(empty_req)], label="agent:ingest-no-root")
        assert_rc(no_root, 2, "agent ingest 缺 --work-root")
        expect("--work-root" in ((no_root.stdout or "") + (no_root.stderr or "")),
               "缺 --work-root 诊断应说明 --work-root")
        assert_agent_output_clean("agent:ingest-no-root", no_root)
        missing_root = work / "no-such-workroot"
        bad_root = run_agent(["--work-root", str(missing_root), "ingest", "--request", str(empty_req)],
                             label="agent:ingest-bad-root")
        assert_rc(bad_root, 2, "agent ingest 无效工作根")
        broot_out = (bad_root.stdout or "") + (bad_root.stderr or "")
        expect("当前实例不可用" in broot_out and "运维" in broot_out, "无效工作根应投影为通用实例不可用")
        expect(str(missing_root) not in broot_out, "无效工作根输出不应回显工作根路径")
        assert_agent_output_clean("agent:ingest-bad-root", bad_root, root=missing_root)
        old_flag = run_agent(["--work-root", str(connector_data), "ingest", "--config", "/tmp/ignored",
                              "--request", str(empty_req)], label="agent:old-flag")
        assert_rc(old_flag, 2, "agent 旧 --config 参数应退出 2")
        old_out = (old_flag.stdout or "") + (old_flag.stderr or "")
        expect("--config" not in old_out and "未知参数" in old_out, "旧参数被拒时不应回显参数名且应提示未知参数")
        assert_agent_output_clean("agent:old-flag", old_flag)

        log("验证 status/info --json、在线三态、start/stop/restart/logs 与容器挂载")
        wait_cli_state(install_dir=connector_install, want_state="running", want_online=True)
        st_proc, st = cli_json(["status", "--json"], label="connector:status-running")
        check_status(st, install_dir=connector_install, process_state="running", online=True, center_url=center_url)
        info_proc, info = cli_json(["info", "--json"], label="connector:info")
        check_info(info, install_dir=connector_install, version=connector_release_version, center_url=center_url)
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
        # 离线：连接器停止时 mcp config 仍输出完整配置，且不启动容器。
        stopped_cfg_proc = run_mcp_config(["mcp", "config", "--json"], label="connector:mcp-config-stopped")
        stopped_cfg = parse_mcp_config("connector:mcp-config-stopped", stopped_cfg_proc)
        M.assert_mcp_config_data(
            stopped_cfg, label="connector:mcp-config-stopped", mcp_port=args.mcp_port, pat=alice_pat,
            data_dir=connector_data, ca_file=connector_ca, install_kind="container",
        )
        expect_eq(container_id(connector_project, "connector"), "", "停止时 mcp config 不应启动连接器容器")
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

        log("验证本地 MCP 端点（HTTP 回环、Host 白名单、认证/Origin/方法/媒体类型/协议版本、旧 HTTPS /mcp 404、仅回环监听、PAT 缺失与轮换）")
        probe = mcp_probe(alice_pat)
        mcp_summary = M.expect_mcp_endpoint_contract(
            probe, mcp_spec, label="容器", expected_version=connector_app_version,
            forbidden=[alice_pat, connector_credential],
        )
        M.expect_mcp_host_allowlist(args.mcp_port, alice_pat, mcp_spec, label="容器")
        M.expect_mcp_local_surface(args.mcp_port, alice_pat, mcp_spec, label="容器")
        M.expect_mcp_https_endpoint_gone(args.connector_port, ca_path, alice_pat, mcp_spec, label="容器")
        lan_ip = M.lan_ipv4()
        M.expect_mcp_loopback_only(args.mcp_port, lan_ip, label="容器")
        # 容器 host 网络：宿主可直接访问 MCP HTTP；容器无额外端口映射，仅挂载 /data。
        conn_cid_mcp = container_id(connector_project, "connector")
        expect(bool(conn_cid_mcp), "未找到运行中的连接器容器")
        net_mode = run(["docker", "inspect", "-f", "{{.HostConfig.NetworkMode}}", conn_cid_mcp], check=False).stdout.strip()
        expect_eq(net_mode, "host", "连接器容器应使用 host 网络（MCP HTTP 直接监听宿主回环）")
        published = run(["docker", "port", conn_cid_mcp], check=False).stdout.strip()
        expect_eq(published, "", "连接器容器不应发布额外端口映射（host 网络）")
        expect_eq(container_mounts(connector_project, "connector"), ["/data"], "MCP 运行期间连接器仍只挂载 /data")
        loopback_only_verified = True
        log(f"  宿主可访问 http://127.0.0.1:{args.mcp_port}/mcp；仅回环监听（ss=127.0.0.1:{args.mcp_port}）；旧 HTTPS /mcp 404")
        # 本地只读工具：guide 原始 Markdown（无 structuredContent）；root 最小 JSON = 宿主数据目录（非 /data）；
        # 两者不调用中心（审计总数不变）；容器 FEEDSTOCK_CONNECTOR_WORK_ROOT 等于宿主数据目录。
        def audit_total() -> int:
            rr = admin.call("POST", "/audit/query", query={"page": 1, "page_size": 1})
            expect_status(rr, 200, label="audit total")
            return int((rr.data or {}).get("total", 0))

        guide_source = (ROOT / "src" / "internal" / "agentguide" / "guide.md").read_text(encoding="utf-8")
        audit_before_local = audit_total()
        guide_res = probe.call_tool("feedstock_get_ingest_guide", {}, req_id=50)
        M.expect_local_guide(
            guide_res, label="容器 MCP ingest guide", req_id=50, expected_text=guide_source,
            forbidden=[alice_pat, connector_credential],
        )
        capture("mcp:tool-ingest-guide", guide_res.text)
        root_res = probe.call_tool("feedstock_get_ingest_work_root", {}, req_id=51)
        root_data = M.expect_local_work_root(
            root_res, label="容器 MCP ingest work_root", req_id=51, expected_root=connector_data,
            forbidden=[alice_pat, connector_credential],
        )
        capture("mcp:tool-ingest-work-root", root_res.text)
        expect_eq(audit_total(), audit_before_local, "本地 guide/root 工具不应调用中心（审计总数应不变）")
        conn_env_raw = run(["docker", "inspect", "-f", "{{range .Config.Env}}{{println .}}{{end}}", conn_cid_mcp], check=False).stdout
        expect(f"FEEDSTOCK_CONNECTOR_WORK_ROOT={connector_data}" in conn_env_raw.splitlines(),
               "容器 FEEDSTOCK_CONNECTOR_WORK_ROOT 应等于宿主数据目录")
        expect(str(root_data.get("work_root")) != "/data", "MCP 工作根不得返回容器内 /data")
        # PAT 缺失：/mcp 503、mcp config 退出 2 并提示 setup；恢复后正常。
        pat_bytes = connector_pat.read_bytes()
        pat_mode = H.mode_of(connector_pat)
        hidden = connector_secrets / "pat.txt.hidden"
        os.replace(connector_pat, hidden)
        try:
            M.expect_mcp_pat_not_configured(probe, mcp_spec, label="容器 PAT 缺失")
            no_pat_proc = run_mcp_config(["mcp", "config", "--json"], label="connector:mcp-config-no-pat")
            assert_rc(no_pat_proc, 2, "PAT 缺失时 mcp config 退出码")
            expect_eq((no_pat_proc.stdout or "").strip(), "", "PAT 缺失时 mcp config stdout 应为空")
            no_pat_err = no_pat_proc.stderr or ""
            expect("PAT" in no_pat_err and "setup" in no_pat_err, "PAT 缺失时 mcp config 应提示 PAT 与 setup")
            expect("fspat_" not in no_pat_err, "PAT 缺失错误不应包含 PAT 字面量")
            no_pat_client = run_mcp_config(["mcp", "config", "--client"], label="connector:mcp-config-no-pat-client")
            assert_rc(no_pat_client, 2, "PAT 缺失时 mcp config --client 退出码")
            expect_eq((no_pat_client.stdout or "").strip(), "", "PAT 缺失时 mcp config --client stdout 应为空")
            no_pat_client_err = no_pat_client.stderr or ""
            expect("PAT" in no_pat_client_err and "setup" in no_pat_client_err,
                   "PAT 缺失时 mcp config --client 应提示 PAT 与 setup")
            expect("fspat_" not in no_pat_client_err, "PAT 缺失 --client 错误不应包含 PAT 字面量")
        finally:
            os.replace(hidden, connector_pat)
            os.chmod(connector_pat, pat_mode)
        expect_eq(connector_pat.read_bytes(), pat_bytes, "PAT 文件恢复后内容应一致")
        # PAT 轮换（仅本地 PAT 文件）：旧 PAT 401、新 PAT 可 initialize；恢复后旧 PAT 可用。
        fake_pat = "fspat_" + uuid.uuid4().hex
        add_secret("pats", fake_pat)
        connector_pat.write_text(fake_pat + "\n", encoding="utf-8")
        os.chmod(connector_pat, 0o600)
        try:
            M.expect_mcp_problem(probe.tools_list(), mcp_spec, "pat_mismatch", label="容器 PAT 轮换后旧 PAT")
            new_res = probe.initialize(pat=fake_pat, headers={M.REQUEST_ID_HEADER: "mcp-e2e-rotated"})
            new_doc = M.expect_mcp_jsonrpc(
                new_res, label="容器 PAT 轮换后新 PAT", expect_id=1, request_id="mcp-e2e-rotated"
            )
            expect_eq(((new_doc.get("result") or {}).get("serverInfo") or {}).get("name"), "feedstock_mcp",
                      "轮换后新 PAT 应可 initialize")
        finally:
            connector_pat.write_bytes(pat_bytes)
            os.chmod(connector_pat, pat_mode)
        expect_eq(connector_pat.read_bytes(), pat_bytes, "PAT 轮换恢复后文件内容应一致")
        M.expect_mcp_initialize(probe, mcp_spec, label="容器 PAT 恢复后", req_id=27)
        wait_cli_state(install_dir=connector_install, want_state="running", want_online=True)
        mcp_report.update({
            "endpoint": "http://127.0.0.1:%d/mcp" % args.mcp_port,
            "mcp_port": args.mcp_port,
            "https_endpoint": "removed (404 resource.not_found)",
            "server": mcp_summary.get("server"),
            "tools": mcp_summary.get("tools"),
            "host_allowlist": {
                "allowed": [f"127.0.0.1:{args.mcp_port}", f"localhost:{args.mcp_port}",
                            f"[::1]:{args.mcp_port}"],
                "rejected": ["missing", "evil.example", "other-port", "no-port", "duplicate"],
            },
            "mcp_port_other_paths_404": ["/health", "/v1/projects/ingest", "/v1/files/content", "/", "/mcp/", "/MCP"],
            "loopback_only": {"ss_listen": f"127.0.0.1:{args.mcp_port}",
                              "lan_tcp_connect": "refused" if lan_ip else "not-tested"},
            "container_network_mode": "host",
            "published_ports": [],
            "host_reaches_mcp_http": True,
            "pat_lifecycle": {"missing_503": True, "rotation_immediate": True, "config_exit_2": True},
        })
        ok("本地 MCP 端点（HTTP 回环/Host 白名单/认证/Origin/方法/媒体类型/协议版本/旧 HTTPS 404/仅回环/PAT 生命周期）通过")

        fixture = connector_data / "fixture" / "hello.txt"
        fixture.parent.mkdir(parents=True, exist_ok=True)
        fixture_marker = "FEEDSTOCK-OFFLINE-RAW-" + uuid.uuid4().hex[:8].upper()
        fixture_text = "feedstock offline package e2e " + uuid.uuid4().hex + " " + fixture_marker + "\n"
        fixture.write_text(fixture_text, encoding="utf-8")
        fixture_hash = H.sha256_file(fixture)
        add_secret("raw_markers", fixture_marker)
        project_name = f"离线安装包验证项目-{uniq_tag}"
        # 宿主绝对路径（位于 data 外）：复制到 <data>/.ingest-tmp/<任务>/ 并改写 local_disk_path。
        ingest_src = work / "ingest-src"
        (ingest_src / "a").mkdir(parents=True, exist_ok=True)
        (ingest_src / "b").mkdir(parents=True, exist_ok=True)
        host_rel = f"host-note-{uniq_tag}.md"
        host_file = ingest_src / host_rel
        host_marker = "FEEDSTOCK-OFFLINE-HOST-RAW-" + uuid.uuid4().hex[:8].upper()
        host_bytes = f"# 宿主路径夹具 {uniq_tag}\n\n唯一原文标记: {host_marker}\n".encode("utf-8")
        host_file.write_bytes(host_bytes)
        os.chmod(host_file, 0o644)
        host_file = host_file.resolve()
        host_hash = H.sha256_file(host_file)
        add_secret("raw_markers", host_marker)
        # 相对路径：按 CLI 当前工作目录（cwd_elsewhere）解析。
        rel_file = cwd_elsewhere / "rel-note.txt"
        rel_marker = "FEEDSTOCK-OFFLINE-REL-RAW-" + uuid.uuid4().hex[:8].upper()
        rel_bytes = f"# 相对路径夹具\n\n唯一原文标记: {rel_marker}\n".encode("utf-8")
        rel_file.write_bytes(rel_bytes)
        rel_hash = H.sha256_file(rel_file)
        add_secret("raw_markers", rel_marker)
        # 不同目录同名文件（dup.txt）：复制为唯一临时文件名，避免冲突。
        dup_a = ingest_src / "a" / "dup.txt"
        dup_b = ingest_src / "b" / "dup.txt"
        dup_a_marker = "FEEDSTOCK-OFFLINE-DUPA-RAW-" + uuid.uuid4().hex[:8].upper()
        dup_b_marker = "FEEDSTOCK-OFFLINE-DUPB-RAW-" + uuid.uuid4().hex[:8].upper()
        dup_a.write_bytes(f"dup A {dup_a_marker}\n".encode("utf-8"))
        dup_b.write_bytes(f"dup B {dup_b_marker}\n".encode("utf-8"))
        dup_a_hash = H.sha256_file(dup_a)
        dup_b_hash = H.sha256_file(dup_b)
        add_secret("raw_markers", dup_a_marker)
        add_secret("raw_markers", dup_b_marker)
        # 项目标签含唯一探针，用于 MCP 检索 tags 过滤与日志脱敏断言。
        request_path = work / "ingest-request.json"
        request_path.write_text(json.dumps({
            "schema_version": "1",
            "project": {
                "name": project_name,
                "summary": "离线安装/更新包端到端验证项目（/data、宿主绝对/相对路径、多文件与重名）。",
                "tags": ["离线安装", "容器", mcp_tag_token],
            },
            "files": [
                {
                    "path": "fixture/hello.txt", "local_disk_path": "/data/fixture/hello.txt",
                    "summary": "离线安装包验证夹具（/data 兼容路径）。", "content_hash": fixture_hash, "classification": "L1",
                },
                {
                    "path": host_rel, "local_disk_path": str(host_file),
                    "summary": f"宿主绝对路径夹具 {uniq_tag}（复制到 .ingest-tmp 并改写）。",
                    "content_hash": host_hash, "classification": "L1",
                },
                {
                    "path": "rel-note.txt", "local_disk_path": "rel-note.txt",
                    "summary": "相对路径夹具（按 CLI cwd 解析）。", "content_hash": rel_hash, "classification": "L1",
                },
                {
                    "path": "dup-a.txt", "local_disk_path": str(dup_a),
                    "summary": "同名文件 A（dup.txt）。", "content_hash": dup_a_hash, "classification": "L1",
                },
                {
                    "path": "dup-b.txt", "local_disk_path": str(dup_b),
                    "summary": "同名文件 B（dup.txt）。", "content_hash": dup_b_hash, "classification": "L1",
                },
            ],
        }, ensure_ascii=False), encoding="utf-8")
        os.chmod(request_path, 0o600)
        request_bytes_before = request_path.read_bytes()
        ingest_root = connector_data / ".ingest-tmp"
        # validate（可选 --work-root 语义）：不传工作根时 /data 视图仅给非阻断提示；传容器工作根时映射到宿主
        # 数据目录并核对 hash；错误 /data hash 阻断且不创建 .ingest-tmp；原请求不变。
        val_no_root = run_agent(["validate", "--request", str(request_path)],
                                label="agent:validate-no-root", cwd=cwd_elsewhere)
        assert_rc(val_no_root, 0, "agent validate（不传工作根）")
        vnr_out = (val_no_root.stdout or "") + "\n" + (val_no_root.stderr or "")
        expect("[OK]" in vnr_out and "[INFO]" in vnr_out and "容器视图路径" in vnr_out,
               "validate 不传工作根时应对 /data 视图路径给非阻断提示并退出 0")
        expect(not ingest_root.exists(), "validate 不应创建 .ingest-tmp")
        assert_agent_output_clean("agent:validate-no-root", val_no_root)
        val_root = run_agent(["--work-root", str(connector_data), "validate", "--request", str(request_path)],
                             label="agent:validate-with-root", cwd=cwd_elsewhere)
        assert_rc(val_root, 0, "agent validate（容器工作根）")
        vr_out = (val_root.stdout or "") + "\n" + (val_root.stderr or "")
        expect("[OK]" in vr_out and "5 个文件的 content_hash 与本地文件一致" in vr_out,
               "validate 传容器工作根时应映射 /data 并核对全部 5 个文件 hash")
        expect("容器视图路径" not in vr_out, "validate 传工作根后不应再有未核对提示")
        expect(not ingest_root.exists(), "validate 不应创建 .ingest-tmp")
        assert_agent_output_clean("agent:validate-with-root", val_root)
        bad_req = work / "ingest-request-bad-data-hash.json"
        bad_req_obj = json.loads(request_path.read_text(encoding="utf-8"))
        bad_req_obj["files"][0]["content_hash"] = "0" * 64
        bad_req.write_text(json.dumps(bad_req_obj, ensure_ascii=False), encoding="utf-8")
        os.chmod(bad_req, 0o600)
        val_bad = run_agent(["--work-root", str(connector_data), "validate", "--request", str(bad_req)],
                            label="agent:validate-bad-data-hash", cwd=cwd_elsewhere)
        assert_rc(val_bad, 1, "agent validate（/data 视图坏 hash）应退出 1")
        vb_out = (val_bad.stdout or "") + "\n" + (val_bad.stderr or "")
        expect("content_hash" in vb_out and "不符" in vb_out, "validate 应报告 /data 映射后的 content_hash 不符")
        expect(not ingest_root.exists(), "validate 失败不应创建 .ingest-tmp")
        expect_eq(request_path.read_bytes(), request_bytes_before, "validate 不应修改原始请求文件")
        assert_agent_output_clean("agent:validate-bad-data-hash", val_bad)
        # ingest 必须 --work-root；自动预检通过后按容器语义复制宿主文件到 .ingest-tmp 并改写，/data 路径保持不变。
        ingest = run_agent(["--work-root", str(connector_data), "ingest", "--request", str(request_path)],
                           label="agent:ingest", cwd=cwd_elsewhere, timeout=300)
        assert_rc(ingest, 0, "agent ingest")
        assert_agent_output_clean("agent:ingest", ingest)
        ingest_out = (ingest.stdout or "") + "\n" + (ingest.stderr or "")
        ingest_json = last_json_line(ingest.stdout)
        expect_eq(ingest_json.get("status"), "created", "ingest status")
        project_id = ingest_json.get("project_id")
        expect(bool(project_id), "ingest 未返回 project_id")
        # 容器 ingest 的临时目录/锁/请求不变性断言。
        expect_eq(request_path.read_bytes(), request_bytes_before, "ingest 不应修改用户原始请求文件")
        expect(not (connector_data / "storage" / "locks").exists(), "容器 ingest 不应创建 data/storage/locks")
        expect(not ingest_root.exists() or not any(ingest_root.iterdir()),
               "ingest 成功后 .ingest-tmp 任务目录应清理（根目录可保留为空）")
        expect_eq(container_mounts(connector_project, "connector"), ["/data"], "ingest 后连接器仍只挂载 /data")
        card = search_project(alice, project_name)
        expect_eq(card.get("project_id"), project_id, "search project_id")
        detail = project_detail(alice, project_id)
        files = {f.get("path"): f for f in (detail.get("files") or [])}
        expected_files = {
            "fixture/hello.txt": fixture_hash,
            host_rel: host_hash,
            "rel-note.txt": rel_hash,
            "dup-a.txt": dup_a_hash,
            "dup-b.txt": dup_b_hash,
        }
        for rel_path, want_hash in expected_files.items():
            expect(rel_path in files, f"项目详情缺少 {rel_path}")
            expect_eq(files[rel_path].get("content_hash"), want_hash, f"{rel_path} content_hash")
        expect(not (connector_data / "storage" / "locks").exists(), "检索/详情后 data/storage/locks 仍不应存在")
        expect(not ingest_root.exists() or not any(ingest_root.iterdir()), ".ingest-tmp 清理后仍为空")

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
        fetch_and_download(host_rel, host_file.read_bytes(), host_hash, "host")
        fetch_and_download("dup-b.txt", dup_b.read_bytes(), dup_b_hash, "dup-b")
        ok("容器 ingest（/data + 宿主绝对/相对 + 多文件/重名）、.ingest-tmp 清理、无 storage/locks 与直连取数通过")

        log("验证 MCP 五工具（3 中心真实调用 + 2 本地只读）：搜索/详情/访问申请错误映射、指南/工作根最小包络、溯源字段、日志脱敏")
        mcp_forbidden = [
            alice_pat, connector_credential, fixture_marker, host_marker, rel_marker,
            dup_a_marker, dup_b_marker, mcp_q_token, mcp_purpose_token,
        ]
        # q 探针：不命中数据，验证 q 不回显、不进日志；结果字段仍完整。
        r_q = probe.call_tool(
            "feedstock_search_projects", {"q": mcp_q_token, "search_mode": "keyword", "top_k": 5}, req_id=20
        )
        s_q = M.expect_tool_success(r_q, label="容器 MCP search（q 探针）", req_id=20, forbidden=mcp_forbidden)
        capture("mcp:tool-search-q-token", r_q.text)
        expect_eq(s_q.get("request_id"), M.transport_request_id(r_q), "MCP search request_id 与传输 ID")
        # 真实搜索：uniq_tag 命中项目名与宿主夹具路径；tags 过滤命中项目标签；断言溯源字段。
        r_search = probe.call_tool(
            "feedstock_search_projects",
            {"q": uniq_tag, "search_mode": "keyword", "tags": [mcp_tag_token], "top_k": 5},
            req_id=21,
        )
        s_search = M.expect_tool_success(r_search, label="容器 MCP search", req_id=21, forbidden=mcp_forbidden)
        capture("mcp:tool-search", r_search.text)
        expect_eq(s_search.get("schema_version"), "1", "MCP search schema_version")
        expect_eq(s_search.get("request_id"), M.transport_request_id(r_search), "MCP search request_id 与传输 ID")
        items = s_search.get("items") or []
        card_m = next((it for it in items if isinstance(it, dict) and it.get("project_id") == project_id), None)
        expect(card_m is not None, f"MCP search 未命中已接入项目（total={s_search.get('total')}）")
        expect_eq(card_m.get("project_name"), project_name, "MCP search 卡片 project_name")
        expect_eq(card_m.get("connector_id"), connector_id, "MCP search 卡片 connector_id")
        expect_eq(card_m.get("connector_online"), True, "MCP search 卡片 connector_online")
        expect_eq(card_m.get("project_max_classification"), "L1", "MCP search 卡片 project_max_classification")
        expect_eq((card_m.get("owner") or {}).get("user_id"), alice_user_id, "MCP search 卡片 owner")
        expect_eq(card_m.get("access_summary"), "direct", "MCP search 卡片 access_summary")
        expect(isinstance(card_m.get("updated_at"), str) and card_m["updated_at"] != "", "MCP search 卡片 updated_at")
        mfiles = {f.get("path"): f for f in (card_m.get("matched_files") or []) if isinstance(f, dict)}
        expect(host_rel in mfiles, "MCP search 命中文件缺少宿主夹具路径")
        mf = mfiles[host_rel]
        expect_eq(mf.get("file_id"), files[host_rel]["file_id"], "MCP search matched_files file_id")
        expect_eq(mf.get("content_hash"), host_hash, "MCP search matched_files content_hash")
        expect_eq(mf.get("classification"), "L1", "MCP search matched_files classification")
        expect_eq(mf.get("access_status"), "owner", "MCP search matched_files access_status")

        r_get = probe.call_tool("feedstock_get_project", {"project_id": project_id}, req_id=22)
        s_get = M.expect_tool_success(r_get, label="容器 MCP get_project", req_id=22, forbidden=mcp_forbidden)
        capture("mcp:tool-get-project", r_get.text)
        expect_eq(s_get.get("project_id"), project_id, "MCP get_project project_id")
        expect_eq(s_get.get("project_name"), project_name, "MCP get_project project_name")
        expect_eq(s_get.get("connector_id"), connector_id, "MCP get_project connector_id")
        expect_eq(s_get.get("connector_online"), True, "MCP get_project connector_online")
        expect_eq(s_get.get("project_max_classification"), "L1", "MCP get_project project_max_classification")
        expect_eq((s_get.get("owner") or {}).get("user_id"), alice_user_id, "MCP get_project owner")
        expect_eq(s_get.get("request_id"), M.transport_request_id(r_get), "MCP get_project request_id 与传输 ID")
        gfiles = {f.get("path"): f for f in (s_get.get("files") or []) if isinstance(f, dict)}
        for rel_path, want_hash in expected_files.items():
            expect(rel_path in gfiles, f"MCP get_project 缺少文件 {rel_path}")
            expect_eq(gfiles[rel_path].get("file_id"), files[rel_path]["file_id"], f"MCP get_project {rel_path} file_id")
            expect_eq(gfiles[rel_path].get("content_hash"), want_hash, f"MCP get_project {rel_path} content_hash")
            expect_eq(gfiles[rel_path].get("classification"), "L1", f"MCP get_project {rel_path} classification")
            expect_eq(gfiles[rel_path].get("access_status"), "owner", f"MCP get_project {rel_path} access_status")
        host_file_id = gfiles[host_rel]["file_id"]

        # 错误映射：不存在项目 → resource.not_found；所有者自申 → validation.failed/access.denied；
        # manage_grants → mcp.invalid_arguments（不访问中心、不回显 purpose）。
        missing_id = str(uuid.uuid4())
        r_missing = probe.call_tool("feedstock_get_project", {"project_id": missing_id}, req_id=23)
        e_missing = M.expect_tool_error(
            r_missing, label="容器 MCP get_project 不存在", req_id=23, code="resource.not_found",
            forbidden=[alice_pat, connector_credential, missing_id],
        )
        capture("mcp:tool-error-not-found", r_missing.text)
        r_self = probe.call_tool(
            "feedstock_request_access",
            {"resource_type": "file", "resource_id": host_file_id, "action": "view", "purpose": "所有者自申（应拒绝）"},
            req_id=24,
        )
        e_self = M.expect_tool_error(
            r_self, label="容器 MCP request_access 所有者自申", req_id=24,
            codes=("validation.failed", "access.denied"),
            forbidden=[alice_pat, connector_credential, host_marker],
        )
        capture("mcp:tool-error-self-request", r_self.text)
        r_bad = probe.call_tool(
            "feedstock_request_access",
            {"resource_type": "file", "resource_id": host_file_id, "action": "manage_grants", "purpose": mcp_purpose_token},
            req_id=25,
        )
        e_bad = M.expect_tool_error(
            r_bad, label="容器 MCP request_access manage_grants", req_id=25, code="mcp.invalid_arguments",
            forbidden=[alice_pat, connector_credential, mcp_purpose_token],
        )
        capture("mcp:tool-error-invalid-args", r_bad.text)
        for label, err in (("not_found", e_missing), ("self_request", e_self), ("invalid_args", e_bad)):
            expect(isinstance(err.get("request_id"), str) and err["request_id"] != "", f"{label} 错误缺少 request_id")
        # 日志：仅安全元数据；不得出现 PAT/凭据/q/tags/purpose/请求体/原文/查询词 uniq_tag。
        mcp_logs = capture_connector_logs("connector:mcp-logs")
        for needle in ('"/mcp"', "request completed", "mcp tool call", "feedstock_search_projects",
                       "feedstock_get_project", "feedstock_request_access",
                       "feedstock_get_ingest_guide", "feedstock_get_ingest_work_root"):
            expect(needle in mcp_logs, f"容器连接器日志缺少 MCP 安全元数据 {needle!r}")
        for forbidden in (alice_pat, connector_credential, fixture_marker, host_marker, rel_marker,
                          dup_a_marker, dup_b_marker, mcp_q_token, mcp_tag_token, mcp_purpose_token,
                          uniq_tag, str(connector_data), "本指南由", "feedstock 数据接入指南",
                          "Authorization", "Bearer ", "jsonrpc", "purpose"):
            expect(forbidden not in mcp_logs, f"容器连接器日志命中禁止内容（长度 {len(forbidden)} 的探针/字段）")
        mcp_report.update({
            "search_ok": True,
            "get_project_ok": True,
            "provenance_fields": ["connector_id", "path", "content_hash", "updated_at", "connector_online",
                                  "classification", "access_status", "access_summary"],
            "errors": {"not_found": "resource.not_found", "self_request": e_self.get("code"),
                       "manage_grants": "mcp.invalid_arguments"},
            "request_access_pending": "covered_by_e2e_installers_two_user_l2_flow",
            "local_tools": {
                "guide_equals_agentguide": True,
                "guide_has_no_structured_content": True,
                "work_root": str(connector_data),
                "work_root_is_host_data_dir": True,
                "work_root_not_container_data": True,
                "container_env_work_root": True,
                "no_center_calls": True,
            },
            "logs_no_sensitive": True,
        })
        ok("MCP 搜索/详情/访问申请错误映射、溯源字段与日志脱敏通过")

        log("验证 mcp config（--client HTTP URL 可直接粘贴并驱动 /mcp、--json 字段/URL/PAT/CA 保留/指纹/data_dir/下载命令/mcpServers、--home、人读敏感提示、未 setup）")
        cfg_proc = run_mcp_config(["mcp", "config", "--json"], label="connector:mcp-config-json")
        cfg_data = parse_mcp_config("connector:mcp-config-json", cfg_proc)
        M.assert_mcp_config_data(
            cfg_data, label="connector:mcp-config-json", mcp_port=args.mcp_port, pat=alice_pat,
            data_dir=connector_data, ca_file=connector_ca, install_kind="container",
        )
        home_proc = run_mcp_config(
            ["mcp", "config", "--json"], label="connector:mcp-config-home-json",
            prefix=["--home", str(connector_install)],
        )
        home_data = parse_mcp_config("connector:mcp-config-home-json", home_proc)
        M.assert_mcp_config_data(
            home_data, label="connector:mcp-config-home-json", mcp_port=args.mcp_port, pat=alice_pat,
            data_dir=connector_data, ca_file=connector_ca, install_kind="container",
        )
        human_proc = run_mcp_config(
            ["mcp", "config"], label="connector:mcp-config-human", prefix=["--home", str(connector_install)]
        )
        assert_rc(human_proc, 0, "mcp config 人读退出码")
        expect_eq((human_proc.stderr or "").strip(), "", "mcp config 人读 stderr 应为空")
        htext = human_proc.stdout or ""
        for token in (f"http://127.0.0.1:{args.mcp_port}/mcp", "MCP 端口:",
                      f"{args.mcp_port}（仅 127.0.0.1", "Host 白名单", "明文 HTTP 回环，无需 CA",
                      alice_pat, "敏感", "勿写入日志",
                      str(connector_ca), str(connector_data), "/data", M.MCP_DOWNLOAD_COMMAND,
                      "mcpServers", "mcp config --client", "仅同主机", "ca trust"):
            expect(token in htext, f"容器 mcp config 人读输出缺少 {token!r}")
        expect("https://127.0.0.1" not in htext, "容器 mcp config 人读输出不应再出现 HTTPS MCP URL")
        for forbidden in (connector_credential, "PRIVATE KEY", fixture_marker, host_marker, rel_marker,
                          dup_a_marker, dup_b_marker):
            expect(forbidden not in htext, "容器 mcp config 人读输出不应包含连接器凭据/私钥/原文")
        expect('"type"' not in htext, "容器 mcp config 人读示例不应含 type 字段")
        # --client：stdout 仅可直接粘贴的完整 JSON；用输出中的 url/headers 直接调用 /mcp。
        client_proc = run_mcp_config(
            ["mcp", "config", "--client"], label="connector:mcp-config-client",
            prefix=["--home", str(connector_install)],
        )
        assert_rc(client_proc, 0, "mcp config --client 退出码")
        expect_eq((client_proc.stderr or "").strip(), "", "mcp config --client stderr 应为空")
        try:
            client_data = json.loads((client_proc.stdout or "").strip())
        except Exception:  # noqa: BLE001
            raise AssertionError("mcp config --client 输出不是合法 JSON")
        client_entry = M.assert_mcp_client_config_data(
            client_data, label="connector:mcp-config-client", mcp_port=args.mcp_port, pat=alice_pat,
        )
        expect_eq(client_entry, (cfg_data.get("mcpServers") or {}).get("feedstock_mcp"),
                  "mcp config --client 的 feedstock_mcp 应与 --json mcpServers 条目一致")
        expect("feedstock 本地 MCP 配置" not in (client_proc.stdout or ""),
               "mcp config --client stdout 不应混入人读文本")
        client_probe = M.McpProbe.from_client_config(client_data, label="container-client-config")  # HTTP 回环，无需 CA
        M.expect_mcp_initialize(client_probe, mcp_spec, label="按 --client 配置", req_id=40,
                                forbidden=mcp_forbidden)
        M.expect_mcp_tools_list(client_probe, mcp_spec, label="按 --client 配置", req_id=41,
                                forbidden=mcp_forbidden)
        r_client_search = client_probe.call_tool(
            "feedstock_search_projects",
            {"q": uniq_tag, "search_mode": "keyword", "tags": [mcp_tag_token], "top_k": 5},
            req_id=42,
        )
        s_client_search = M.expect_tool_success(
            r_client_search, label="按 --client 配置 search", req_id=42, forbidden=mcp_forbidden,
        )
        expect(any(it.get("project_id") == project_id for it in (s_client_search.get("items") or [])),
               "按 --client 配置搜索未命中已接入项目")
        r_client_get = client_probe.call_tool("feedstock_get_project", {"project_id": project_id}, req_id=43)
        s_client_get = M.expect_tool_success(
            r_client_get, label="按 --client 配置 get_project", req_id=43, forbidden=mcp_forbidden,
        )
        expect_eq(s_client_get.get("project_id"), project_id, "按 --client 配置 get_project project_id")
        expect_eq(s_client_get.get("project_name"), project_name, "按 --client 配置 get_project project_name")
        combo_proc = run_mcp_config(
            ["mcp", "config", "--client", "--json"], label="connector:mcp-config-client-json"
        )
        assert_rc(combo_proc, 2, "mcp config --client --json 退出码")
        expect_eq((combo_proc.stdout or "").strip(), "", "mcp config --client --json stdout 应为空")
        expect("不能同时使用 --client 与 --json" in (combo_proc.stderr or ""),
               "mcp config --client --json 应提示互斥")
        # 未安装 / 未 setup（有 install.env 与控制入口但缺 connector.json）→ 退出 2、无 JSON stdout、提示 setup。
        empty_dir = work / "mcp-config-empty"
        empty_dir.mkdir(parents=True, exist_ok=True)
        e_proc = run_mcp_config(
            ["mcp", "config", "--json"], label="connector:mcp-config-not-installed",
            prefix=["--home", str(empty_dir)],
        )
        assert_rc(e_proc, 2, "未安装目录 mcp config 退出码")
        expect_eq((e_proc.stdout or "").strip(), "", "未安装目录 mcp config stdout 应为空")
        e_err = e_proc.stderr or ""
        expect("install.env" in e_err or "安装" in e_err, "未安装目录错误应说明缺少 install.env/安装")
        ec_proc = run_mcp_config(
            ["mcp", "config", "--client"], label="connector:mcp-config-not-installed-client",
            prefix=["--home", str(empty_dir)],
        )
        assert_rc(ec_proc, 2, "未安装目录 mcp config --client 退出码")
        expect_eq((ec_proc.stdout or "").strip(), "", "未安装目录 mcp config --client stdout 应为空")
        ec_err = ec_proc.stderr or ""
        expect("install.env" in ec_err or "安装" in ec_err, "未安装目录 --client 错误应说明缺少 install.env/安装")
        unsetup_dir = work / "mcp-config-unsetup"
        (unsetup_dir / "data").mkdir(parents=True, exist_ok=True)
        shutil.copy2(connector_install / "connector.sh", unsetup_dir / "connector.sh")
        os.chmod(unsetup_dir / "connector.sh", 0o755)
        (unsetup_dir / "install.env").write_text(
            "INSTALL_FORMAT=1\nINSTALL_KIND=container\n"
            f"INSTALL_DIR={unsetup_dir}\nCONNECTOR_DATA_DIR={unsetup_dir / 'data'}\nCONNECTOR_PORT=9999\n",
            encoding="utf-8",
        )
        u_proc = run_mcp_config(
            ["mcp", "config", "--json"], label="connector:mcp-config-not-setup",
            prefix=["--home", str(unsetup_dir)],
        )
        assert_rc(u_proc, 2, "未 setup 目录 mcp config 退出码")
        expect_eq((u_proc.stdout or "").strip(), "", "未 setup 目录 mcp config stdout 应为空")
        u_err = u_proc.stderr or ""
        expect("setup" in u_err and ("connector.json" in u_err or "尚未完成" in u_err),
               "未 setup 错误应提示先完成 setup")
        expect("fspat_" not in u_err, "未 setup 错误不应包含 PAT 字面量")
        uc_proc = run_mcp_config(
            ["mcp", "config", "--client"], label="connector:mcp-config-not-setup-client",
            prefix=["--home", str(unsetup_dir)],
        )
        assert_rc(uc_proc, 2, "未 setup 目录 mcp config --client 退出码")
        expect_eq((uc_proc.stdout or "").strip(), "", "未 setup 目录 mcp config --client stdout 应为空")
        uc_err = uc_proc.stderr or ""
        expect("setup" in uc_err and ("connector.json" in uc_err or "尚未完成" in uc_err),
               "未 setup --client 错误应提示先完成 setup")
        expect("fspat_" not in uc_err, "未 setup --client 错误不应包含 PAT 字面量")
        mcp_config_report.update({
            "json_fields": list(cfg_data.keys()),
            "url": cfg_data.get("url"),
            "ca_fingerprint_matches": cfg_data.get("ca_fingerprint") == H.cert_fingerprint(connector_ca),
            "download_command": cfg_data.get("download_command"),
            "client_fields": list(client_data.keys()),
            "client_entry_fields": list(client_entry.keys()),
            "client_used_for_mcp": {"initialize": True, "tools_list": True, "search": True, "get_project": True},
            "offline_when_stopped": True,
            "home_selection": True,
            "human_has_pat_by_design_and_warning": True,
            "not_installed_and_not_setup_exit_2": True,
        })
        ok("容器 mcp config（--client 可直接粘贴并驱动 /mcp、--json 字段/离线/--home/人读敏感提示/未 setup）通过")

        log("验证宿主侧 agent CLI download（--work-root 直连取数/原子落盘，不创建已退役的 .download-tmp；六字段、覆盖/目录/错误文件/未运行）")
        dl_dir = work / "downloads"
        target = dl_dir / "nested" / "host-download.md"
        expect(not target.parent.exists(), "下载前父目录不应存在（验证父目录由宿主创建）")
        base_args = ["download", "--work-root", str(connector_data), "--project-id", project_id,
                     "--file-id", host_file_id]
        download_root = connector_data / ".download-tmp"
        data_before_dl = data_marker(connector_install, [
            "data/connector.json", "data/secrets/pat.txt", f"data/storage/blobs/sha256/{host_hash}",
        ])
        dl = run_agent([*base_args, "--out", str(target), "--json"], label="agent:download-json", timeout=180)
        assert_rc(dl, 0, "宿主侧 download --json 退出码")
        assert_agent_output_clean("agent:download-json", dl)
        expect_eq((dl.stderr or "").strip(), "", "宿主侧 download --json stderr 应为空")
        ddata = json.loads((dl.stdout or "").strip())
        expect_eq(list(ddata.keys()), DOWNLOAD_JSON_FIELDS, "宿主侧 download --json 字段/顺序")
        expect_eq(ddata.get("file_id"), host_file_id, "宿主侧 download file_id")
        expect_eq(ddata.get("project_id"), project_id, "宿主侧 download project_id")
        expect_eq(ddata.get("path"), str(target.resolve()), "宿主侧 download path 为宿主绝对目标")
        expect_eq(ddata.get("bytes"), len(host_bytes), "宿主侧 download bytes")
        expect_eq(ddata.get("sha256"), host_hash, "宿主侧 download sha256")
        expect_eq(ddata.get("content_hash"), host_hash, "宿主侧 download content_hash")
        expect_eq(target.read_bytes(), host_bytes, "宿主侧 download 宿主目标内容应与源文件一致")
        expect_eq(H.mode_of(target), 0o600, "宿主侧 download 目标文件权限")
        expect(not list(target.parent.glob(".feedstock-download*")), "宿主侧 download 后不应残留临时文件")
        expect(not download_root.exists(),
               "宿主侧 download 不应创建已退役的 data/.download-tmp 目录")
        expect(not (connector_data / "storage" / "locks").exists(), "download 不应创建 storage/locks")
        expect_eq(data_marker(connector_install, [
            "data/connector.json", "data/secrets/pat.txt", f"data/storage/blobs/sha256/{host_hash}",
        ]), data_before_dl, "宿主侧 download 不应修改 data 配置/存储")
        expect_eq(container_mounts(connector_project, "connector"), ["/data"], "download 后常驻连接器仍只挂载 /data")
        expect(not str(target).startswith(str(connector_data) + os.sep), "download 目标应在宿主路径而非 data 内")
        dout = (dl.stdout or "") + "\n" + (dl.stderr or "")
        for forbidden in (alice_pat, connector_credential, "fst_", "/v1/files/content"):
            expect(forbidden not in dout, "宿主侧 download 输出不应包含 PAT/凭据/ticket/connector_url")

        # 已存在且未 --force：失败、保留旧目标、.download-tmp 清理。
        stale = b"stale-target-should-not-be-overwritten\n"
        target.write_bytes(stale)
        dl_exists = run_agent([*base_args, "--out", str(target)], label="agent:download-exists", timeout=180)
        assert_rc(dl_exists, 1, "宿主侧 download 目标已存在退出码")
        assert_agent_output_clean("agent:download-exists", dl_exists)
        expect_eq((dl_exists.stdout or "").strip(), "", "宿主侧 download 目标已存在时 stdout 应为空")
        ex_err = dl_exists.stderr or ""
        expect("目标文件已存在" in ex_err and "--force" in ex_err, "已存在诊断应说明目标已存在与 --force")
        expect_eq(target.read_bytes(), stale, "宿主侧 download 未 --force 不应覆盖旧目标")
        expect(not list(target.parent.glob(".feedstock-download*")), "download 失败后不应残留临时文件")
        expect(not download_root.exists(), "失败后不应创建 .download-tmp")

        # --force 覆盖并恢复正确内容。
        dl_force = run_agent(
            [*base_args, "--out", str(target), "--force", "--json"], label="agent:download-force", timeout=180
        )
        assert_rc(dl_force, 0, "宿主侧 download --force 退出码")
        assert_agent_output_clean("agent:download-force", dl_force)
        fdata = json.loads((dl_force.stdout or "").strip())
        expect_eq(fdata.get("sha256"), host_hash, "宿主侧 download --force sha256")
        expect_eq(target.read_bytes(), host_bytes, "宿主侧 download --force 应恢复正确内容")
        expect(not download_root.exists(), "--force 后不应创建 .download-tmp")

        # 目标为目录。
        dtarget = dl_dir / "a-directory"
        dtarget.mkdir(parents=True, exist_ok=True)
        dl_dir_proc = run_agent([*base_args, "--out", str(dtarget)], label="agent:download-directory", timeout=180)
        assert_rc(dl_dir_proc, 1, "宿主侧 download 目标为目录退出码")
        assert_agent_output_clean("agent:download-directory", dl_dir_proc)
        expect("目录" in (dl_dir_proc.stderr or ""), "宿主侧 download 目标为目录诊断应说明目录")
        expect(dtarget.is_dir(), "宿主侧 download 目标为目录失败后不应删除目录")
        expect(not download_root.exists(), "目录失败后不应创建 .download-tmp")

        # 错误文件 ID：中心错误映射、不写目标、不回显 ID、.download-tmp 清理。
        wrong_fid = str(uuid.uuid4())
        target_w = dl_dir / "wrong.md"
        dl_wrong = run_agent(
            ["download", "--work-root", str(connector_data), "--project-id", project_id,
             "--file-id", wrong_fid, "--out", str(target_w), "--json"],
            label="agent:download-wrong-file", timeout=180,
        )
        assert_rc(dl_wrong, 1, "宿主侧 download 错误文件退出码")
        assert_agent_output_clean("agent:download-wrong-file", dl_wrong)
        wout = (dl_wrong.stdout or "") + (dl_wrong.stderr or "")
        expect("resource.not_found" in wout, "宿主侧 download 错误文件应透传 resource.not_found")
        expect(wrong_fid not in wout, "宿主侧 download 错误输出不应回显 file_id")
        expect(not target_w.exists(), "宿主侧 download 错误文件不应创建目标")
        expect(not download_root.exists(), "错误文件后不应创建 .download-tmp")

        # 工作根不可用：退出 2、通用实例不可用投影、不回显工作根路径、不创建目标。
        missing_root = work / f"no-such-download-root-{uuid.uuid4().hex[:8]}"
        target_mr = dl_dir / "missing-root.md"
        dl_bad_root = run_agent(
            ["download", "--work-root", str(missing_root), "--project-id", project_id,
             "--file-id", host_file_id, "--out", str(target_mr), "--json"],
            label="agent:download-missing-root", timeout=180,
        )
        assert_rc(dl_bad_root, 2, "宿主侧 download 工作根不可用退出码")
        mrout = (dl_bad_root.stdout or "") + (dl_bad_root.stderr or "")
        expect("当前实例不可用" in mrout and "运维" in mrout,
               "工作根不可用时 download 应投影为当前实例不可用并交由运维处理")
        expect(str(missing_root) not in mrout and "no-such-download-root" not in mrout,
               "工作根不可用时 download 不应回显工作根路径")
        expect(not target_mr.exists(), "工作根不可用时 download 不应创建目标")
        assert_agent_output_clean("agent:download-missing-root", dl_bad_root, root=missing_root)
        expect(not download_root.exists(), "工作根不可用后不应创建 .download-tmp")

        # 连接器未运行：退出 1 + 交由运维处理提示（不给出运维命令）；启动后 MCP/中心检索仍可用。
        dl_stop = run_cli(["stop"], label="connector:download-stop", timeout=180)
        assert_rc(dl_stop, 0, "download 前 stop 退出码")
        wait_cli_state(install_dir=connector_install, want_state="stopped", want_online=False)
        target_s = dl_dir / "stopped.md"
        dl_stopped = run_agent([*base_args, "--out", str(target_s), "--json"], label="agent:download-stopped", timeout=180)
        assert_rc(dl_stopped, 1, "连接器未运行时 download 退出码")
        assert_agent_output_clean("agent:download-stopped", dl_stopped)
        sout = (dl_stopped.stdout or "") + (dl_stopped.stderr or "")
        expect(("连接器" in sout and "运维" in sout) or "无法连接中心服务" in sout,
               "连接器未运行诊断应说明原因并交由运维处理")
        expect("feedstock-connector start" not in sout, "连接器未运行诊断不应给出运维命令")
        expect(not target_s.exists(), "连接器未运行时 download 不应创建目标")
        dl_start = run_cli(["start"], label="connector:download-start", timeout=180)
        assert_rc(dl_start, 0, "download 后 start 退出码")
        wait_cli_state(install_dir=connector_install, want_state="running", want_online=True)
        # 下载后 MCP 与中心检索仍可用。
        r_after = probe.call_tool("feedstock_get_project", {"project_id": project_id}, req_id=26)
        s_after = M.expect_tool_success(
            r_after, label="下载后 MCP get_project", req_id=26,
            forbidden=[alice_pat, connector_credential, host_marker, fixture_marker],
        )
        afiles = {f.get("path"): f for f in (s_after.get("files") or []) if isinstance(f, dict)}
        expect(host_rel in afiles and afiles[host_rel].get("content_hash") == host_hash,
               "下载后 MCP 仍应返回项目文件与 hash")
        capture("mcp:tool-get-project-after-download", r_after.text)
        sra = alice.call("POST", "/search", query={"q": uniq_tag, "search_mode": "keyword"})
        expect_status(sra, 200, label="下载后中心检索")
        expect(any(it.get("project_id") == project_id for it in ((sra.data or {}).get("items") or [])),
               "下载后中心检索仍应命中项目")
        download_report.update({
            "method": "feedstock-connector-agent --work-root download（宿主侧 agent CLI；容器安装实例）",
            "json_fields": DOWNLOAD_JSON_FIELDS,
            "path_is_host_target": True,
            "bytes": len(host_bytes),
            "sha256": host_hash,
            "download_tmp_not_used": True,
            "only_data_mounted": True,
            "force_overwrite": True,
            "exists_fails_without_force": True,
            "directory_fails": True,
            "wrong_file_maps_not_found": True,
            "stopped_connector_fails_with_start_hint": True,
            "mcp_and_center_search_after_download": True,
        })
        ok("宿主侧 agent CLI download（--work-root 直连取数/原子落盘、无 .download-tmp、覆盖/目录/错误/未运行）与下载后 MCP/检索通过")

        log("验证容器宿主侧 ca download/ca trust（不调用 Docker、连接器停止时可用、不修改系统信任）")
        ca_dir = work / "ca-cli"
        ca_cwd = ca_dir / "cwd-default"
        ca_cwd.mkdir(parents=True, exist_ok=True)
        trusted_root = H.make_fake_trust_root(work / "trust-roots" / "container-trusted", connector_ca, trusted=True)
        untrusted_root = H.make_fake_trust_root(work / "trust-roots" / "container-untrusted", connector_ca, trusted=False)
        fake_bin = ca_dir / "fake-bin"
        H.make_fake_sudo(fake_bin)
        env_untrusted = {
            "CONNECTOR_CA_TRUST_ROOT": str(untrusted_root),
            "CONNECTOR_CA_TRUST_EUID": "1000",
            "PATH": f"{fake_bin}:{conn_env()['PATH']}",
        }
        env_trusted = {"CONNECTOR_CA_TRUST_ROOT": str(trusted_root), "CONNECTOR_CA_TRUST_EUID": "1000"}
        fake_anchor = untrusted_root / "usr" / "local" / "share" / "ca-certificates" / "feedstock-connector-ca.crt"
        trusted_anchor = trusted_root / "usr" / "local" / "share" / "ca-certificates" / "feedstock-connector-ca.crt"
        ca_bytes = connector_ca.read_bytes()
        ca_cli_fp = H.cert_fingerprint(connector_ca)
        env_before_ca = (connector_install / "install.env").read_bytes()

        # 停止连接器：ca 命令不要求连接器运行，也不得启动容器或调用 Docker。
        st_ca = run_cli(["stop"], label="ca:stop-connector", timeout=180)
        assert_rc(st_ca, 0, "ca 测试前 stop 连接器")
        wait_cli_state(install_dir=connector_install, want_state="stopped", want_online=False)
        expect_eq(container_id(connector_project, "connector"), "", "ca 测试前连接器容器应已停止")

        # ca download 默认写当前目录；只落文件，不改系统信任/实例 CA/install.env。
        dl_default = run_cli(["--home", str(connector_install), "ca", "download"], label="ca:download-default",
                             cwd=ca_cwd)
        assert_rc(dl_default, 0, "ca download 默认")
        default_file = ca_cwd / "feedstock-deployment-ca.crt"
        expect(default_file.is_file(), "ca download 默认应写当前目录 feedstock-deployment-ca.crt")
        expect_eq(default_file.read_bytes(), ca_bytes, "ca download 默认内容应与实例 CA 一致")
        expect_eq(H.mode_of(default_file), 0o644, "ca download 目标文件权限")
        dout = (dl_default.stdout or "") + "\n" + (dl_default.stderr or "")
        for token in ("已导出部署 CA 到", str(default_file), "SHA-256", ca_cli_fp, "来源", "实例 CA",
                      "未修改系统信任", "feedstock-connector ca trust"):
            expect(token in dout, f"容器 ca download 人读输出缺少 {token!r}")
        expect(not fake_anchor.exists(), "ca download 不应写入系统信任锚文件")
        expect_eq((connector_install / "install.env").read_bytes(), env_before_ca, "ca download 不应修改 install.env")
        expect_eq(connector_ca.read_bytes(), ca_bytes, "ca download 不应修改实例 CA")
        expect_eq(container_id(connector_project, "connector"), "", "ca download 不应启动连接器容器")

        # 已存在未 --force；--force --json；--out 嵌套。
        stale = b"stale-container-ca-target\n"
        default_file.write_bytes(stale)
        dl_exists = run_cli(["--home", str(connector_install), "ca", "download"], label="ca:download-exists",
                            cwd=ca_cwd)
        assert_rc(dl_exists, 1, "ca download 目标已存在")
        expect_eq((dl_exists.stdout or "").strip(), "", "ca download 目标已存在时 stdout 应为空")
        expect("目标文件已存在" in (dl_exists.stderr or "") and "--force" in (dl_exists.stderr or ""),
               "ca download 已存在诊断应说明目标已存在与 --force")
        expect_eq(default_file.read_bytes(), stale, "ca download 未 --force 不应覆盖旧目标")
        dl_force = run_cli(["--home", str(connector_install), "ca", "download", "--force", "--json"],
                           label="ca:download-force-json", cwd=ca_cwd)
        assert_rc(dl_force, 0, "ca download --force --json")
        expect_eq((dl_force.stderr or "").strip(), "", "ca download --force --json stderr 应为空")
        fdata = last_json_line(dl_force.stdout)
        H.assert_ca_download_json(fdata, label="容器 ca download --force --json", ca_file=default_file,
                                  sha256=ca_cli_fp, source="instance", bytes_=len(ca_bytes))
        expect_eq(default_file.read_bytes(), ca_bytes, "ca download --force 应恢复正确 CA 内容")
        out_nested = ca_dir / "nested" / "certs" / "deploy-ca.crt"
        dl_out = run_cli(["--home", str(connector_install), "ca", "download", "--out", str(out_nested), "--json"],
                         label="ca:download-out-json")
        assert_rc(dl_out, 0, "ca download --out --json")
        odata = last_json_line(dl_out.stdout)
        H.assert_ca_download_json(odata, label="容器 ca download --out --json", ca_file=out_nested,
                                  sha256=ca_cli_fp, source="instance", bytes_=len(ca_bytes))
        expect_eq(out_nested.read_bytes(), ca_bytes, "ca download --out 内容应与实例 CA 一致")
        expect_eq(H.mode_of(out_nested), 0o644, "ca download --out 文件权限")

        # 中心获取：宿主侧临时移走本地 CA，并把实例 TLS 校验指向副本；ca download 经中心 /api/v1/ca 获取。
        center_target = ca_dir / "from-center.crt"
        ca_tls_copy = connector_secrets / "ca-tls-copy.crt"
        ca_tls_copy.write_bytes(ca_bytes)
        cfg_bytes_before = connector_config.read_bytes()
        cfg_mode = H.mode_of(connector_config)
        cfg_live = json.loads(cfg_bytes_before.decode("utf-8"))
        cfg_live["ca_cert_file"] = "/data/secrets/ca-tls-copy.crt"
        local_ca_backup = ca_dir / "local-ca-backup.crt"
        os.replace(connector_ca, local_ca_backup)
        try:
            connector_config.write_text(json.dumps(cfg_live, ensure_ascii=False, indent=2), encoding="utf-8")
            os.chmod(connector_config, cfg_mode)
            dl_center = run_cli(
                ["--home", str(connector_install), "ca", "download", "--out", str(center_target), "--json"],
                label="ca:download-from-center",
            )
            assert_rc(dl_center, 0, "ca download 本地 CA 缺失时应从中心获取")
            cdata = last_json_line(dl_center.stdout)
            H.assert_ca_download_json(cdata, label="容器 ca download 中心获取", ca_file=center_target,
                                      sha256=ca_cli_fp, source="center", bytes_=len(ca_bytes))
            expect_eq(center_target.read_bytes(), ca_bytes, "中心获取的 CA 内容应与部署 CA 一致")
            expect(not connector_ca.exists(), "ca download 中心获取不应重建实例 secrets/ca.crt")
        finally:
            connector_config.write_bytes(cfg_bytes_before)
            os.chmod(connector_config, cfg_mode)
            os.replace(local_ca_backup, connector_ca)
            try:
                ca_tls_copy.unlink()
            except OSError:
                pass

        # ca trust 非 TTY 未 --yes：退出 2；--yes 失败：退出 1 + 手工命令；fake root 已信任：退出 0。
        t_notty = run_cli(["--home", str(connector_install), "ca", "trust", "--json"],
                          label="ca:trust-notty-json", overrides=env_untrusted, timeout=60)
        assert_rc(t_notty, 2, "ca trust 非 TTY 未 --yes")
        expect_eq((t_notty.stderr or "").strip(), "", "ca trust 非 TTY --json stderr 应为空")
        tdata = last_json_line(t_notty.stdout)
        H.assert_ca_trust_json(tdata, label="容器 ca trust 非 TTY", ca_file=connector_ca, ca_fingerprint=ca_cli_fp,
                               trusted=False, action="failed", manual_required=True, message_contains=("--yes", "终端"))
        expect(not fake_anchor.exists(), "ca trust 非 TTY 不应写入 fake root 锚文件")
        t_yes = run_cli(["--home", str(connector_install), "ca", "trust", "--yes", "--json"],
                        label="ca:trust-yes-fail-json", overrides=env_untrusted, timeout=60)
        assert_rc(t_yes, 1, "ca trust --yes 失败")
        expect_eq((t_yes.stderr or "").strip(), "", "ca trust --yes --json stderr 应为空")
        ydata = last_json_line(t_yes.stdout)
        H.assert_ca_trust_json(ydata, label="容器 ca trust --yes 失败", ca_file=connector_ca,
                               ca_fingerprint=ca_cli_fp, trusted=False, action="failed", manual_required=True,
                               message_contains=("未安装",))
        expect("sudo install" in (ydata.get("manual_command") or ""), "ca trust 失败手工命令应包含 sudo install")
        expect(not fake_anchor.exists(), "ca trust --yes 失败不得写入 fake root 锚文件")
        expect_eq(H.env_get(connector_install / "install.env", "CA_TRUST_STATE"), "not_installed",
                  "ca trust 失败后 install.env CA_TRUST_STATE 应为 not_installed")
        t_trusted = run_cli(["--home", str(connector_install), "ca", "trust", "--json"],
                            label="ca:trust-already-json", overrides=env_trusted, timeout=60)
        assert_rc(t_trusted, 0, "ca trust 已信任 --json")
        adata = last_json_line(t_trusted.stdout)
        H.assert_ca_trust_json(adata, label="容器 ca trust 已信任", ca_file=connector_ca,
                               ca_fingerprint=ca_cli_fp, trusted=True, action="already_trusted",
                               store=str(trusted_anchor))
        expect_eq(H.env_get(connector_install / "install.env", "CA_TRUST_STATE"), "trusted",
                  "ca trust 已信任后 install.env CA_TRUST_STATE 应为 trusted")
        t_human = run_cli(["--home", str(connector_install), "ca", "trust"], label="ca:trust-already-human",
                          overrides=env_trusted, timeout=60)
        assert_rc(t_human, 0, "ca trust 已信任人读")
        thout = (t_human.stdout or "") + (t_human.stderr or "")
        expect("已受系统信任" in thout and "无需安装" in thout, "ca trust 已信任人读输出应说明已信任/无需安装")
        expect("是否将部署 CA" not in thout, "已信任时不应再询问确认")

        # --home 未配置实例：退出 2、stdout 空、提示安装；ca 帮助；不提供 ca status。
        ca_empty = ca_dir / "empty-instance"
        ca_empty.mkdir(parents=True, exist_ok=True)
        for label, cli_args in (
            ("ca:download-not-installed", ["--home", str(ca_empty), "ca", "download", "--json"]),
            ("ca:trust-not-installed", ["--home", str(ca_empty), "ca", "trust", "--json"]),
        ):
            bad = run_cli(cli_args, label=label, timeout=60)
            assert_rc(bad, 2, f"{label} 未配置实例")
            expect_eq((bad.stdout or "").strip(), "", f"{label} 未配置实例 stdout 应为空")
            expect("install.env" in (bad.stderr or "") or "安装" in (bad.stderr or ""),
                   f"{label} 未配置实例错误应说明缺少安装/install.env")
            expect("fspat_" not in (bad.stderr or ""), f"{label} 未配置实例错误不应包含 PAT 字面量")
        ca_help = run_cli(["ca", "--help"], label="ca:help")
        assert_rc(ca_help, 0, "ca --help")
        chelp = (ca_help.stdout or "") + (ca_help.stderr or "")
        for token in ("ca download", "ca trust", "--out", "--force", "--yes", "退出码"):
            expect(token in chelp, f"容器 ca 帮助缺少 {token!r}")
        ca_status = run_cli(["ca", "status"], label="ca:status-unknown")
        assert_rc(ca_status, 2, "ca status 未提供")
        expect("未知子命令" in (ca_status.stderr or ""), "ca status 应提示未知子命令")

        # 全部 ca 命令在宿主侧执行：连接器仍停止、未启动容器。
        expect_eq(container_id(connector_project, "connector"), "", "ca 命令不应启动连接器容器")
        ca_report = {
            "download_json_fields": H.CA_DOWNLOAD_JSON_FIELDS,
            "trust_json_fields": H.CA_TRUST_JSON_FIELDS,
            "host_side_execution": True,
            "connector_stopped_ok": True,
            "container_not_started": True,
            "download": {"default_cwd": True, "out_nested": True, "force": True, "exists_fails": True,
                         "source_instance": True, "source_center": True, "only_writes_file": True},
            "trust": {"non_tty_exit_2": True, "yes_failure_exit_1_manual": True,
                      "fake_root_already_trusted": True, "home_unconfigured_exit_2": True},
            "system_trust_untouched": True,
        }
        # 恢复连接器运行，继续升级/重装。
        start_ca = run_cli(["start"], label="ca:start-connector", timeout=180)
        assert_rc(start_ca, 0, "ca 测试后 start 连接器")
        wait_cli_state(install_dir=connector_install, want_state="running", want_online=True)
        M.expect_mcp_initialize(mcp_probe(alice_pat, label="ca 后"), mcp_spec, label="ca 测试后", req_id=27)
        ok("容器宿主侧 ca download/ca trust（实例/中心、--out/--force/--json、非 TTY 退出 2、fake root 已信任/失败退出 1+手工命令、容器未启动）通过")

        log("升级路径：同目录重跑安装器并验证 data/ 保留、自定义 MCP 端口保留与旧 skills/.download-tmp/旧 agent 工具清理")
        for rel in ("skills/legacy", "data/skills/legacy", "data/.download-tmp/legacy"):
            d = connector_install / rel
            d.mkdir(parents=True, exist_ok=True)
            (d / "LEGACY.txt").write_text("legacy artifact\n", encoding="utf-8")
        # 预置可确认归属（--version 前缀匹配）的旧 agent 工具；升级应清理，不保留旧命令入口。
        for old_bin in OLD_CONNECTOR_BINS:
            lp = cli_dir / old_bin
            lp.write_text(f"#!/bin/sh\necho '{old_bin} 0.1.0-legacy'\n", encoding="utf-8")
            os.chmod(lp, 0o755)
        for helper in ("connector-control.sh", "connector-ca-trust.sh", "connector-cli.sh"):
            hp = connector_install / helper
            hp.write_text("#!/bin/sh\n# legacy helper\n", encoding="utf-8")
            os.chmod(hp, 0o755)
        upgrade_rels = [
            "data/connector.json", "data/secrets/pat.txt", "data/secrets/ca.crt", "data/secrets/tls.crt",
            f"data/storage/blobs/sha256/{fixture_hash}", f"data/storage/blobs/sha256/{host_hash}",
        ]
        before = data_marker(connector_install, upgrade_rels)
        installed_at = H.env_get(connector_install / "install.env", "INSTALLED_AT")
        upgrade_proc = run_connector_installer("connector:upgrade", connector_install, port=args.connector_port,
                                               cli_dir_arg=None, setup_args=[], trust="env0")
        assert_rc(upgrade_proc, 0, "连接器容器升级")
        uout = (upgrade_proc.stdout or "") + "\n" + (upgrade_proc.stderr or "")
        expect("升级完成" in uout or "升级并重新配置完成" in uout, "升级输出未显示完成摘要")
        expect("数据目录" in uout, "升级输出未说明数据目录")
        expect("系统信任" in uout and "跳过" in uout, "升级（CONNECTOR_INSTALL_TRUST_CA=0）应报告系统信任跳过")
        expect(f"http://127.0.0.1:{args.mcp_port}/mcp" in uout, "升级输出应显示保留的自定义 MCP 地址")
        expect_eq(data_marker(connector_install, upgrade_rels), before, "升级后 data/ 与存储应保留")
        expect(not (connector_install / "skills").exists(), "升级后旧 skills/ 应清理")
        expect(not (connector_data / "skills").exists(), "升级后 data/skills 应清理")
        state = H.load_env_file(connector_install / "install.env")
        expect_eq(state.get("INSTALLED_AT"), installed_at, "升级应保留 INSTALLED_AT")
        expect_eq(state.get("INSTALL_KIND"), "container", "升级后 INSTALL_KIND")
        expect_eq(state.get("MCP_PORT"), str(args.mcp_port), "升级未传 --mcp-port 应保留自定义 MCP 端口")
        expect_eq(state.get("CA_TRUST_STATE"), "skipped", "升级（CONNECTOR_INSTALL_TRUST_CA=0）CA_TRUST_STATE")
        expect_eq(state.get("SOURCE_VERSION"), connector_release_version, "升级后 SOURCE_VERSION")
        expect_eq(state.get("SOURCE_APP_VERSION"), connector_app_version, "升级后 SOURCE_APP_VERSION")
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
        expect_eq(files[host_rel].get("content_hash"), host_hash, "升级后宿主夹具 hash 应保留")
        expect(not (connector_data / "storage" / "locks").exists(), "升级后仍不应出现 storage/locks")
        expect(not (connector_data / ".ingest-tmp").exists() or not any((connector_data / ".ingest-tmp").iterdir()),
               "升级后 .ingest-tmp 不应残留任务目录")
        expect(not (connector_data / ".download-tmp").exists(),
               "升级后旧 data/.download-tmp 残留应清理（宿主侧 Go 下载不再使用该目录）")
        for old_bin in OLD_CONNECTOR_BINS:
            expect(not (cli_dir / old_bin).exists(), f"升级后旧 agent 工具残留应清理: {old_bin}")
        for helper in ("connector-control.sh", "connector-ca-trust.sh", "connector-cli.sh"):
            expect(not (connector_install / helper).exists(), f"升级后旧 helper 残留应清理: {helper}")
        cfg_up = json.loads(connector_config.read_text(encoding="utf-8"))
        expect_eq(cfg_up.get("mcp_listen_port"), args.mcp_port, "升级后 connector.json mcp_listen_port 应保留自定义端口")
        # 升级后 MCP 随新连接器容器恢复：initialize/tools/list/search。
        probe_up = mcp_probe(alice_pat, label="容器升级后")
        M.expect_mcp_initialize(probe_up, mcp_spec, label="容器升级后", req_id=30)
        M.expect_mcp_tools_list(probe_up, mcp_spec, label="容器升级后", req_id=31)
        r_up = probe_up.call_tool(
            "feedstock_search_projects", {"q": uniq_tag, "search_mode": "keyword", "top_k": 5}, req_id=32
        )
        s_up = M.expect_tool_success(
            r_up, label="容器升级后 MCP search", req_id=32,
            forbidden=[alice_pat, connector_credential, host_marker, fixture_marker],
        )
        expect(any(it.get("project_id") == project_id for it in (s_up.get("items") or [])),
               "升级后 MCP 搜索应仍命中项目")
        capture("mcp:tool-search-after-upgrade", r_up.text)
        capture("connector:install-info.txt", (connector_install / "install-info.txt").read_text(encoding="utf-8", errors="replace"))
        capture("connector:install.env", (connector_install / "install.env").read_text(encoding="utf-8", errors="replace"))
        ok("升级后 data/、连接器身份、检索、MCP 与旧 skills/.download-tmp 清理通过")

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
        for tool in ("feedstock-connector", "feedstock-connector-agent"):
            expect((cli_dir / tool).is_file(), f"指针指向其他实例时默认卸载不应删除 CLI/agent 入口 {tool}")
        for old_bin in OLD_CONNECTOR_BINS:
            expect(not (cli_dir / old_bin).exists(), f"升级安装后不应再出现旧 agent 工具 {old_bin}")
        expect_eq(pointer_path.read_text(encoding="utf-8").strip(), str(other_dir),
                  "指针指向其他实例时默认卸载不应删除/修改当前指针")
        expect_eq(container_id(connector_project, "connector"), "", "卸载应停止并移除连接器容器")
        expect(other_dir.is_dir(), "卸载不应删除其他实例目录")

        # 3) 从保留的 data/ 重装（复用已有连接器/PAT/证书），验证数据与检索仍可用
        reinstall_args = [
            "--non-interactive",
            "--center-url", center_url,
            "--public-fetch-origin", public_fetch_origin,
            "--heartbeat-interval-ms", CONNECTOR_HEARTBEAT_MS,
            "--tls-cert-file", "/data/secrets/tls.crt",
            "--tls-key-file", "/data/secrets/tls.key",
        ]
        reinstall_proc = run_connector_installer("connector:reinstall-from-data", connector_install,
                                                 port=args.connector_port, cli_dir_arg=cli_dir,
                                                 setup_args=reinstall_args, trust="none",
                                                 env_overrides={"CONNECTOR_CA_TRUST_ROOT": str(trusted_root)})
        assert_rc(reinstall_proc, 0, "从保留 data/ 重装")
        rout = (reinstall_proc.stdout or "") + "\n" + (reinstall_proc.stderr or "")
        expect("系统信任" in rout and ("已受系统信任" in rout or "已信任" in rout),
               "重装（fake root 已信任）应报告系统信任已受信任")
        expect_eq(H.env_get(connector_install / "install.env", "CA_TRUST_STATE"), "trusted",
                  "重装（fake root 已信任）CA_TRUST_STATE 应为 trusted")
        expect_eq(H.env_get(connector_install / "install.env", "MCP_PORT"), str(args.mcp_port),
                  "重装应保留自定义 MCP 端口")
        wait_cli_state(install_dir=connector_install, want_state="running", want_online=True)
        _, reinstalled = cli_json(["status", "--json"], label="connector:status-reinstalled")
        check_status(reinstalled, install_dir=connector_install, process_state="running", online=True, center_url=center_url)
        expect_eq(pointer_path.read_text(encoding="utf-8").strip(), str(connector_install),
                  "重装后当前指针应指向本实例")
        cfg_after = json.loads(connector_config.read_text(encoding="utf-8"))
        expect_eq(cfg_after.get("connector_id"), connector_id, "重装后 connector_id 应保留")
        expect_eq(data_marker(connector_install, upgrade_rels), before, "重装后 data/ 与存储应保留")
        search_project(alice, project_name)
        # 从保留 data/ 重装后 MCP 立即恢复（同一 PAT/连接器身份）。
        probe_re = mcp_probe(alice_pat, label="重装后")
        M.expect_mcp_initialize(probe_re, mcp_spec, label="重装后", req_id=33)
        r_re = probe_re.call_tool(
            "feedstock_search_projects", {"q": uniq_tag, "search_mode": "keyword", "top_k": 5}, req_id=34
        )
        s_re = M.expect_tool_success(
            r_re, label="重装后 MCP search", req_id=34,
            forbidden=[alice_pat, connector_credential, host_marker, fixture_marker],
        )
        expect(any(it.get("project_id") == project_id for it in (s_re.get("items") or [])),
               "重装后 MCP 搜索应仍命中项目")

        # 4) 指针指向自身：--purge-data --yes 彻底清理 data/、安装目录、全局 CLI 与指针
        uninstall_purge = run_cli(["--home", str(connector_install), "uninstall", "--purge-data", "--yes"],
                                  label="connector:uninstall-purge", timeout=300)
        assert_rc(uninstall_purge, 0, "卸载 --purge-data --yes")
        pout = (uninstall_purge.stdout or "") + (uninstall_purge.stderr or "")
        expect("数据目录已删除" in pout, "--purge-data 卸载输出应说明数据删除")
        expect(not connector_install.exists(), "卸载 --purge-data 后安装目录应移除")
        expect(not cli_path.exists(), "指针指向自身卸载后应移除全局 CLI")
        for tool in ("feedstock-connector", "feedstock-connector-agent"):
            expect(not (cli_dir / tool).exists(), f"指针指向自身卸载后应移除 CLI/agent 入口 {tool}")
        for old_bin in OLD_CONNECTOR_BINS:
            expect(not (cli_dir / old_bin).exists(), f"卸载后不应残留旧 agent 工具 {old_bin}")
        expect(not pointer_path.exists(), "指针指向自身卸载后应移除当前指针")
        expect(other_dir.is_dir(), "卸载不应删除其他实例目录")
        expect_eq(container_id(connector_project, "connector"), "", "彻底卸载后不应残留连接器容器")
        expect(H.port_is_free(args.mcp_port), "彻底卸载后自定义 MCP 端口应释放")
        expect(H.port_is_free(args.connector_port), "彻底卸载后连接器 HTTPS 端口应释放")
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
        mcp_config_targets = 0
        for label, text, mode in captures:
            if mode == "connector_json":
                sm = {k: v for k, v in secrets.items() if k != "connector_credentials"}
                pats = H.PATTERNS_CONNECTOR_JSON
            elif mode == "mcp_config":
                # `mcp config` 输出按设计含 PAT；仅排除 PAT/ fspat 模式，其余秘密仍须 0 命中。
                mcp_config_targets += 1
                sm = {k: v for k, v in secrets.items() if k != "pats"}
                pats = tuple(p for p in H.PATTERNS_DEFAULT if p != "pattern:fspat")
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
        expect(mcp_config_targets >= 5, "应至少有 mcp config JSON/人读/离线/未 setup 捕获目标")
        print(f"  敏感扫描: {len(captures)} 个目标（其中 mcp config {mcp_config_targets} 个仅 PAT 例外）/ "
              f"{sum(len(v) for v in secrets.values())} 条已知秘密 / "
              f"{len(H.TOKEN_PATTERNS)} 类兜底模式 → 0 命中", flush=True)
        ok("敏感扫描通过（输出/日志/安装信息无秘密）")

        # agent CLI 输出自身凭据/配置/秘密路径/旧命令/旧二进制泄漏扫描（覆盖全部 agent CLI 调用输出）。
        agent_total = len(agent_captures)
        agent_bad: list[str] = []
        for label, text in agent_captures:
            # 捕获首行是测试命令（含 --work-root 参数），自身凭据/路径检查只看命令输出部分。
            body = text.split("\n", 1)[1] if text.startswith("$ ") and "\n" in text else text
            if AGENT_OWN_FORBIDDEN_RE.search(body):
                agent_bad.append(label + ":own-credential-pattern")
            for p in agent_forbidden_paths():
                if p in body:
                    agent_bad.append(label + ":work-root-or-secret-path")
            acounts = H.scan_text(body, secrets, H.PATTERNS_DEFAULT)
            if acounts:
                agent_bad.append(label + ":" + ",".join(sorted(acounts)))
        expect(agent_total >= 10, f"agent CLI 输出扫描目标数量不足（{agent_total}）")
        expect(not agent_bad, f"agent CLI 输出命中自身凭据/配置/旧命令/已知秘密: {sorted(set(agent_bad))[:8]}")
        print(f"  agent CLI: {agent_total} 段输出 → 自身凭据/配置/旧命令/已知秘密 0 命中", flush=True)
        ok("agent CLI 输出自身凭据边界扫描通过")

        print(f"  MCP: endpoint={mcp_report.get('endpoint')} tools={mcp_report.get('tools')} "
              f"https_endpoint={mcp_report.get('https_endpoint')} loopback_only={mcp_report.get('loopback_only')} "
              f"l2_request_access={mcp_report.get('request_access_pending')}", flush=True)
        print(f"  mcp config: fields={len(mcp_config_report.get('json_fields') or [])} "
              f"offline_when_stopped={mcp_config_report.get('offline_when_stopped')} "
              f"ca_fingerprint_matches={mcp_config_report.get('ca_fingerprint_matches')}", flush=True)
        print(f"  ca CLI: host_side={ca_report.get('host_side_execution')} "
              f"connector_stopped_ok={ca_report.get('connector_stopped_ok')} "
              f"trust={ca_report.get('trust')}", flush=True)
        print(f"  download: bytes={download_report.get('bytes')} sha256={download_report.get('sha256')} "
              f"download_tmp_not_used={download_report.get('download_tmp_not_used')}", flush=True)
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
