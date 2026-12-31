#!/usr/bin/env python3
"""部署验证与回归（Linux 自动化）。

由 `scripts/e2e-installers.sh` 调用。流程：
  1. 从中心离线镜像安装/更新包（scripts/package-center-offline.sh 产物）在独立目录/Compose 项目/端口/
     持久化工作目录安装中心；验证离线包内容（无源码/Node、无外置 web/dist、Web 已嵌入二进制）、健康、
     权限、证书 SAN、CA 指纹、公开 /api/v1/ca、初始密码、CA 私钥只读挂载。
  2. 预检 Linux 独立包（顶层 8 文件：安装器/薄 connector.sh/两 Go 二进制/config.example.json/README.md/
     RELEASE-INFO/SHA256SUMS，无 Node/源码/旧 helper/旧二进制）与 Windows 包（19 文件、两 exe、PE/编码/
     SHA256SUMS/RELEASE-INFO、薄转发模板）；从 Linux 独立包顶层 install-connector.sh 非交互安装到隔离安装
     目录（独立 HOME/XDG/CLI 目录）：验证 app/bin 两二进制、data/、connector.sh 薄入口、install.env 布局、
     Go 全局 CLI 与 agent CLI（feedstock-connector-agent）及当前指针；经 PATH 在任意目录调用全局 CLI 验证
     帮助/版本/status/info/start/stop/restart/logs 与 online 三态（true/false/unknown）；验证 agent CLI
     帮助/版本/guide 与 `--work-root` 用法边界、旧参数/旧二进制不可用。
  3. 经 agent CLI `--work-root <数据目录> ingest` 提交 L1 夹具（含宿主绝对 local_disk_path；前置 validate
     校验与预检阻断）→ 中心检索/详情 → fetch-ticket → 直连连接器下载并校验 SHA-256。
  4. 连接器内嵌本地 MCP 实栈：明文 HTTP 回环 `http://127.0.0.1:<mcp_port>/mcp` 的 initialize/tools/list
     （与 spec/mcp 精确一致、五工具=3 中心+2 本地只读、无下载工具、instructions 指引 feedstock 数据接入/
     agent CLI）、本地 guide 原始 Markdown 与 root 最小 JSON（工作根= `<install>/data`，不调用中心）、
     无/错 PAT 401、Origin/方法/媒体类型/协议版本拒绝、Host 白名单（允许/缺失/其他/重复）、仅回环监听、
     旧 HTTPS `/mcp` 404、MCP 端口不提供 `/v1/*`/`/health`；三中心工具真实调用（搜索/详情/访问申请与溯源、
     错误映射、日志无 q/purpose/tags/原文）；MCP 端口占用启动失败与恢复。
  5. 全局 CLI `mcp config`（HTTP 回环 URL；`--json` 9 字段与 CA 字段保留；`--client` 可直接粘贴的完整
     JSON，且用其 url/headers 实际调用 `/mcp`；--home 多实例、离线、旧配置缺 `mcp_listen_port` 时按
     `listen_port + 1` 推导、非法 MCP 端口退出 2、PAT 缺失/未 setup）、agent CLI `--work-root download`
     （真实取数、六字段、字节/SHA-256、--force/已存在/目录/未运行/PAT 缺失、--json 与人读、无敏感输出）、
     `ca download`/`ca trust`（实例 CA/中心获取、--out/--force/--json、非 TTY 退出 2、fake root 已信任/失败
     退出 1 与手工命令、只落文件不改系统信任；fake root 与 fake sudo 隔离，不触碰宿主信任）；PAT 缺失/轮换
     对 `/mcp` 即时生效。
  6. 第二实例（bob 所有，显式不同 MCP 端口）与实例选择、bob 的 L2 项目（经 B 的工作根 agent CLI 提交）：
     alice 经 MCP 搜索/详情/申请 L2 原文，申请 pending 与审计/待办可见；同目录重跑独立安装器升级保留
     data/、连接器身份与默认 MCP 端口、清理旧 skills/.download-tmp 残留、服务与 MCP 恢复；
     `--trust-system-ca` 在 fake root/fake sudo 下失败不误报。
  7. 卸载：非交互无 --yes 拒绝；默认保留 data/ 且不误删其他实例 CLI/指针；--purge-data --yes 彻底清理。
  8. 同目录重跑中心安装器（禁用签发）：验证持久化工作目录/数据保留、/ca 仍可用、
     不挂载 CA 私钥、签发返回 503 connector.certificate_unavailable。
  9. 切换组织 CA（org-ca）：验证 CA 切换、/ca、禁用签发拒绝、数据保留。
 10. 错误路径：安装端口占用（安装器）、CA 指纹不符（连接器 setup），要求明确退出码与脱敏诊断。
 11. 敏感扫描：安装器/setup/CLI/agent CLI/ingest/download/MCP/卸载输出与日志、连接器 install.env 与日志、
     中心 install-info/install.env、center.sh 输出、容器日志、connector.json（允许自身连接器凭据）
     不含密码/PAT/凭据/ticket/私钥/原文标记；agent CLI 输出另做自身凭据/配置/旧命令泄漏扫描；
     `mcp config` 输出按设计含 PAT，不写入日志文件且单独判定。

本脚本不修改产品实现、不触碰开发栈（feedstock）与人工验收栈（feedstock-demo）；
清理与残留校验由 scripts/e2e-installers.sh 负责。连接器验证使用工作目录内的隔离 HOME/XDG/CLI
目录，不写入真实用户目录或系统路径。
"""
from __future__ import annotations

import argparse
import base64
import hashlib
import json
import os
import re
import secrets
import shutil
import signal
import socket
import subprocess
import sys
import time
import urllib.parse
import uuid
import zipfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
sys.path.insert(0, str(HERE.parent / "e2e"))

import deploy_helpers as H  # noqa: E402
import e2e_common  # noqa: E402
import mcp_checks as M  # noqa: E402
from e2e_common import (  # noqa: E402
    AGENT_OWN_FORBIDDEN_RE,
    OLD_CONNECTOR_BINS,
    Client,
    FatalError,
    Suite,
    expect,
    expect_eq,
    expect_field,
    expect_problem,
    expect_status,
    http_request,
    pkce_pair,
    register_secret,
)

ROOT = HERE.parent.parent

# status --json / info --json 固定字段（按序）；任何字段变化都应视为契约破坏。
STATUS_JSON_FIELDS = [
    "install_kind", "install_dir", "config_path", "pat_file",
    "center_url", "process_state", "online", "control_entry",
]
INFO_JSON_FIELDS = [
    "install_format", "install_kind", "install_dir", "config_path",
    "pat_file", "center_url", "control_entry", "source_version", "mcp_url",
]
# `feedstock-connector-agent --work-root download --json` 固定字段（按序）。
DOWNLOAD_JSON_FIELDS = ["file_id", "project_id", "path", "bytes", "sha256", "content_hash"]
# 验收栈将中心离线阈值缩短为 8s（连接器心跳 2s），以便在合理时间内验证 online=false；
# 默认值 60s 仍由产品配置决定，测试只覆盖该配置项生效后的状态转换。
CONNECTOR_OFFLINE_AFTER = "8s"
CONNECTOR_HEARTBEAT_MS = "2000"


# ---------------------------------------------------------------------------
# 小工具
# ---------------------------------------------------------------------------
def must(cond: bool, msg: str) -> None:
    if not cond:
        raise FatalError(msg)


def host_data_marker(install_dir: Path) -> dict[str, tuple[int, str]]:
    """持久化工作目录的稳定标记：文件权限与内容摘要（升级后应保持不变）。"""
    marker: dict[str, tuple[int, str]] = {}
    for rel in ("data/postgres/PG_VERSION", "data/center/admin-initial-password"):
        path = install_dir / rel
        marker[rel] = (H.mode_of(path), H.sha256_file(path))
    return marker


def parse_kv(text: str) -> dict[str, str]:
    out: dict[str, str] = {}
    for line in text.splitlines():
        if "=" in line:
            k, v = line.split("=", 1)
            if re.match(r"^[A-Za-z_][A-Za-z0-9_]*$", k):
                out[k] = v.strip()
    return out


def parse_json_object(text: str) -> dict | None:
    text = (text or "").strip()
    if not text:
        return None
    try:
        obj = json.loads(text)
        if isinstance(obj, dict):
            return obj
    except Exception:  # noqa: BLE001
        pass
    for m in re.finditer(r"\{.*\}", text, re.S):
        try:
            obj = json.loads(m.group(0))
            if isinstance(obj, dict):
                return obj
        except Exception:  # noqa: BLE001
            continue
    return None


def last_lines(text: str, n: int = 30) -> str:
    lines = [ln for ln in (text or "").splitlines() if ln.strip()]
    return "\n".join(lines[-n:])


def mask_path(p: Path) -> str:
    """把绝对路径转为相对工作目录的展示（诊断用，不泄露秘密）。"""
    try:
        return str(p.relative_to(ROOT))
    except ValueError:
        return p.name


class DeployCtx:
    def __init__(self, args: argparse.Namespace):
        self.args = args
        self.work = Path(args.work_dir).resolve()
        self.install_dir = Path(args.install_dir).resolve()
        self.project = args.project
        self.center_port = args.center_port
        self.connector_port = args.connector_port
        # 独立包 A 使用默认 MCP 端口 = listen_port + 1；B 安装时显式指定不同端口。
        self.connector_mcp_port = args.connector_port + 1
        self.access_host = args.access_host
        self.web_origin = f"https://{self.access_host}:{self.center_port}"
        self.center_package = Path(args.center_package).resolve()
        self.connector_linux = Path(args.connector_linux).resolve()
        self.connector_windows = Path(args.connector_windows).resolve()

        self.work.mkdir(parents=True, exist_ok=True)
        self.captures_dir = self.work / "captures"
        self.secrets_dir = self.work / "secrets"
        self.logs_dir = self.work / "logs"
        self.run_dir = self.work / "run"
        # 连接器安装/升级/卸载全程使用工作目录内的隔离 HOME/XDG/CLI 目录与临时 cwd。
        self.connector_home = self.work / "home"
        self.connector_xdg_config = self.work / "xdg-config"
        self.connector_xdg_data = self.work / "xdg-data"
        self.connector_xdg_cache = self.work / "xdg-cache"
        self.connector_cli_dir = self.work / "cli-bin"
        self.connector_cwd = self.work / "cwd-elsewhere"
        for d in (
            self.captures_dir, self.secrets_dir, self.logs_dir, self.run_dir,
            self.connector_home, self.connector_xdg_config, self.connector_xdg_data,
            self.connector_xdg_cache, self.connector_cli_dir, self.connector_cwd,
        ):
            d.mkdir(parents=True, exist_ok=True)
        os.chmod(self.secrets_dir, 0o700)

        self.suite = Suite()
        self.secret_cats: dict[str, set[str]] = {}
        self.captures: list[tuple[str, str, str]] = []

        self.run_id = secrets.token_hex(4)
        self.raw_marker = f"FEEDSTOCK-DEPLOY-RAW-{self.run_id.upper()}"
        self.add_secret("raw_markers", self.raw_marker)
        self.admin_new_pw = f"DeployE2e-Admin-{secrets.token_hex(6)}"
        self.alice_new_pw = f"DeployE2e-Alice-{secrets.token_hex(6)}"
        self.bob_new_pw = f"DeployE2e-Bob-{secrets.token_hex(6)}"
        self.add_secret("passwords", self.admin_new_pw)
        self.add_secret("passwords", self.alice_new_pw)
        self.add_secret("passwords", self.bob_new_pw)
        # MCP 日志脱敏探针：查询词/标签/用途只允许出现在请求体与对应工具结果，不得进入连接器日志。
        self.mcp_q_token = f"MCPQ-{self.run_id.upper()}"
        self.mcp_tag_token = f"MCPTAG-{self.run_id.upper()}"
        self.mcp_purpose_token = f"MCPPURPOSE-{self.run_id.upper()}"

        # 运行期填充
        self.center_pkg_dir: Path | None = None
        self.center_script: Path | None = None
        self.release_info: dict[str, str] = {}
        # 连接器包 RELEASE-INFO（替代旧 BUILD-INFO）；字段：version/release_version/project_version/commit 等。
        self.connector_release: dict[str, str] = {}
        self.windows_info: dict = {}
        self.connector_pkg_dir: Path | None = None
        # 包顶层 Go 主二进制（用于包入口/版本与 setup 错误路径检查）。
        self.connector_bin: Path | None = None
        self.state_main: dict[str, str] = {}
        self.connector_state: dict[str, str] = {}
        self.ca_path: Path = self.install_dir / "app" / "tmp" / "certs" / "ca.crt"
        self.connector_install = self.work / "connector-install"
        self.connector_install_b = self.work / "connector-install-b"
        self.connector_data = self.connector_install / "data"
        self.connector_config = self.connector_data / "connector.json"
        self.connector_secrets = self.connector_data / "secrets"
        self.connector_storage = self.connector_data / "storage"
        self.connector_ca = self.connector_secrets / "ca.crt"
        self.connector_pat = self.connector_secrets / "pat.txt"
        self.connector_logs = self.connector_install / "logs"
        self.connector_pid_path = self.connector_install / ".run" / "connector.pid"
        self.connector_data_b = self.connector_install_b / "data"
        self.connector_ca_b = self.connector_data_b / "secrets" / "ca.crt"
        self.connector_pat_b = self.connector_data_b / "secrets" / "pat.txt"
        self.bob_pat_file = self.secrets_dir / "bob-pat"
        self.connector_pointer = self.connector_xdg_config / "feedstock-connector" / "current"
        self.cli_path = self.connector_cli_dir / "feedstock-connector"
        self.connector_id = ""
        self.connector_credential = ""
        self.alice_pat = ""
        self.alice_user_id = ""
        self.alice_initial_pw = ""
        self.admin_initial_pw = ""
        self.bob_user_id = ""
        self.bob_pat = ""
        self.b_port = 0
        self.b_mcp_port = 0
        self.bob_project_id = ""
        self.bob_project_name = ""
        self.bob_file_id = ""
        self.bob_file_hash = ""
        self.bob_fixture_bytes = b""
        self.initial_pw = ""
        self.initial_pw_hash = ""
        self.admin_client: Client | None = None
        self.alice_pat_client: Client | None = None
        self.project_id = ""
        self.project_name = "部署验证夹具"
        self.file_id = ""
        # 文件名携带 run_id：MCP 检索以 run_id 为 q 时项目名与文件路径同时命中，matched_files 可断言。
        self.file_path = f"规范/部署验证说明-{self.run_id}.md"
        self.file_hash = ""
        self.fixture_bytes = b""
        self.ticket = ""
        self.ca_fp_main = ""
        self.ca_cert_sha_main = ""
        self.data_before: dict[str, tuple[int, str]] = {}
        self.cid_main = ""
        self.scan_result: dict = {}
        self.scan_targets_count = 0
        self.stages: list[str] = []
        self.issues: list[str] = []
        # 实栈证据（写入 report.json；仅非秘密摘要）。
        self.mcp_spec = M.load_mcp_spec(ROOT)
        self.mcp_report: dict = {}
        self.download_report: dict = {}
        self.mcp_config_report: dict = {}
        self.ca_cli_report: dict = {}

    # -- 秘密与脱敏 ---------------------------------------------------------
    def add_secret(self, cat: str, value: str | None) -> None:
        if isinstance(value, str) and len(value) >= 6:
            self.secret_cats.setdefault(cat, set()).add(value)
            register_secret(cat, value)

    def all_secret_values(self) -> list[str]:
        return sorted({v for vs in self.secret_cats.values() for v in vs})

    def redact(self, text: str) -> str:
        return H.redact(text, self.all_secret_values())

    def write_secret(self, name: str, value: str) -> Path:
        p = self.secrets_dir / name
        p.write_text(value + "\n", encoding="utf-8")
        os.chmod(p, 0o600)
        return p

    # -- 捕获与扫描目标 -----------------------------------------------------
    def capture(self, label: str, text: str, mode: str = "default") -> None:
        self.captures.append((label, text, mode))
        safe = re.sub(r"[^A-Za-z0-9_.-]+", "_", label)[:80]
        p = self.captures_dir / f"{len(self.captures):03d}-{safe}.log"
        try:
            # `mcp config` 输出按设计含 PAT 明文：内存中保留用于契约断言，落盘副本必须脱敏，
            # 确保 PAT 不写入任何日志/捕获文件。
            p.write_text(self.redact(text) if mode == "mcp_config" else text, encoding="utf-8")
            os.chmod(p, 0o600)
        except OSError:
            pass

    # -- 环境与子进程 -------------------------------------------------------
    def docker_env(self) -> dict:
        env = os.environ.copy()
        if not env.get("DOCKER_CONFIG"):
            d = os.path.expanduser("~/.docker")
            if not (os.path.isdir(d) and os.access(d, os.W_OK)):
                cfg = self.work / "docker-config"
                cfg.mkdir(parents=True, exist_ok=True)
                env["DOCKER_CONFIG"] = str(cfg)
        for k in ("COMPOSE_PROJECT_NAME", "COMPOSE_FILE", "COMPOSE_ENV_FILES", "COMPOSE_PROFILES"):
            env.pop(k, None)
        # 宿主信任/端口相关变量不继承外部环境；需要时由测试显式注入 fake root/fake sudo。
        for k in ("CONNECTOR_CA_TRUST_ROOT", "CONNECTOR_CA_TRUST_EUID", "CONNECTOR_INSTALL_TRUST_CA",
                  "CENTER_INSTALL_TRUST_CA", "CONNECTOR_MCP_PORT"):
            env.pop(k, None)
        # 验收用中心离线阈值：compose 以 shell 环境覆盖 env 文件中的默认值。
        env["CONNECTOR_OFFLINE_AFTER"] = CONNECTOR_OFFLINE_AFTER
        return env

    def connector_env(self, overrides: dict[str, str] | None = None) -> dict:
        """连接器安装/CLI 的隔离环境：独立 HOME/XDG/CLI 目录，且不继承外部实例/凭据变量。"""
        env = self.docker_env()
        for k in (
            "FEEDSTOCK_CONNECTOR_HOME", "FEEDSTOCK_PAT", "FEEDSTOCK_PAT_FILE", "FEEDSTOCK_USERNAME",
            "CONNECTOR_INSTALL_DIR", "CONNECTOR_INSTALL_PROJECT", "CONNECTOR_INSTALL_PORT",
            "CONNECTOR_INSTALL_NON_INTERACTIVE", "CONNECTOR_INSTALL_CLI_DIR", "CONNECTOR_INSTALL_FORCE_CLI",
            "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME",
        ):
            env.pop(k, None)
        env["HOME"] = str(self.connector_home)
        env["XDG_CONFIG_HOME"] = str(self.connector_xdg_config)
        env["XDG_DATA_HOME"] = str(self.connector_xdg_data)
        env["XDG_CACHE_HOME"] = str(self.connector_xdg_cache)
        env["PATH"] = f"{self.connector_cli_dir}:{env.get('PATH', '')}"
        if overrides:
            env.update(overrides)
        return env

    def run(self, label: str, args: list[str], *, cwd: Path | str | None = None, timeout: float = 180,
            scan: bool = True, mode: str = "default", env: dict | None = None) -> subprocess.CompletedProcess:
        proc = subprocess.run(
            args,
            cwd=str(cwd) if cwd is not None else None,
            env=self.docker_env() if env is None else env,
            stdin=subprocess.DEVNULL,
            capture_output=True,
            text=True,
            timeout=timeout,
        )
        if scan:
            combined = f"$ {' '.join(args)}\n--- stdout ---\n{proc.stdout}\n--- stderr ---\n{proc.stderr}\n"
            self.capture(label, combined, mode)
        return proc

    def run_connector(self, label: str, args: list[str], *, cwd: Path | str | None = None,
                      timeout: float = 180, scan: bool = True, overrides: dict[str, str] | None = None) -> subprocess.CompletedProcess:
        """在隔离环境中运行连接器安装器/控制入口/全局 CLI；默认在任意目录（临时 cwd）执行。"""
        return self.run(
            label, args,
            cwd=self.connector_cwd if cwd is None else cwd,
            timeout=timeout, scan=scan, env=self.connector_env(overrides),
        )

    def scan_text_secrets(self, label: str, text: str) -> None:
        """校验单段 CLI/安装器输出不含任何已知秘密或兜底敏感模式。"""
        sm = {cat: sorted(vals) for cat, vals in self.secret_cats.items() if vals}
        hits = H.scan_text(text, sm, H.PATTERNS_DEFAULT)
        expect(not hits, f"{label} 输出命中敏感内容（仅类别）: {sorted(hits)}")

    def fail_tail(self, label: str, proc: subprocess.CompletedProcess, n: int = 30) -> str:
        tail = last_lines((proc.stdout or "") + "\n" + (proc.stderr or ""), n)
        return f"[{label}] rc={proc.returncode}\n{self.redact(tail)}"

    # -- Compose / center.sh -------------------------------------------------
    def compose_cmd(self, install_dir: Path, args: list[str]) -> list[str]:
        state = H.load_env_file(install_dir / "install.env")
        project = state.get("PROJECT_NAME") or self.project
        base = install_dir / "app" / "docker" / "compose.yaml"
        if state.get("ISSUANCE_ENABLED") == "1":
            override = install_dir / "app" / "docker" / "compose.connector-ca.yaml"
        else:
            override = install_dir / "app" / "docker" / "compose.ca-only.generated.yaml"
        return [
            "docker", "compose", "-p", project,
            "--env-file", str(install_dir / "center.env"),
            "-f", str(base), "-f", str(override),
            "-f", str(install_dir / "app" / "docker" / "compose.host-data.yaml"),
            *args,
        ]

    def compose(self, install_dir: Path, args: list[str], label: str, *, timeout: float = 180,
                scan: bool = False) -> subprocess.CompletedProcess:
        return self.run(label, self.compose_cmd(install_dir, args), timeout=timeout, scan=scan)

    def center_sh(self, install_dir: Path, *args: str, label: str, timeout: float = 120,
                  scan: bool = True) -> subprocess.CompletedProcess:
        return self.run(label, ["bash", str(install_dir / "center.sh"), *args], cwd=install_dir, timeout=timeout, scan=scan)

    def read_initial_password(self, install_dir: Path) -> str:
        """显式调用 center.sh read-password；stdout 不进入扫描目标/日志。"""
        proc = subprocess.run(
            ["bash", str(install_dir / "center.sh"), "read-password"],
            cwd=str(install_dir), env=self.docker_env(), capture_output=True, text=True, timeout=90,
        )
        if proc.returncode != 0:
            raise FatalError("center.sh read-password 失败（不打印其输出）")
        lines = [ln.strip() for ln in (proc.stdout or "").splitlines() if ln.strip()]
        pw = lines[-1] if lines else ""
        if not pw:
            raise FatalError("center.sh read-password 未返回密码")
        self.capture("initial-password:read-password-stderr", proc.stderr or "")
        return pw

    def container_initial_password(self, install_dir: Path) -> str:
        proc = self.compose(install_dir, ["exec", "-T", "center", "sh", "-c", "cat /data/admin-initial-password"], "container:cat-initial-password")
        if proc.returncode != 0:
            raise FatalError("容器内读取 /data/admin-initial-password 失败")
        return (proc.stdout or "").strip()

    def container_password_mode(self, install_dir: Path) -> str:
        proc = self.compose(install_dir, ["exec", "-T", "center", "stat", "-c", "%a", "/data/admin-initial-password"], "container:stat-initial-password")
        return (proc.stdout or "").strip()

    def center_cid(self, install_dir: Path) -> str:
        proc = self.compose(install_dir, ["ps", "-q", "center"], "compose:ps-center")
        cid = (proc.stdout or "").strip().splitlines()
        return cid[0].strip() if cid else ""

    def docker_inspect(self, cid: str, fmt: str) -> str:
        proc = subprocess.run(["docker", "inspect", "-f", fmt, cid], env=self.docker_env(), capture_output=True, text=True, timeout=30)
        if proc.returncode != 0:
            raise FatalError("docker inspect 失败")
        return proc.stdout

    def stale_resources(self) -> list[str]:
        env = self.docker_env()
        out: list[str] = []
        def sh(args: list[str]) -> str:
            p = subprocess.run(args, env=env, capture_output=True, text=True, timeout=30)
            return (p.stdout or "").strip()
        if sh(["docker", "ps", "-aq", "--filter", f"label=com.docker.compose.project={self.project}"]):
            out.append("containers")
        if sh(["docker", "network", "ls", "-q", "--filter", f"label=com.docker.compose.project={self.project}"]):
            out.append("networks")
        if sh(["docker", "volume", "ls", "-q", "--filter", f"label=com.docker.compose.project={self.project}"]):
            out.append("volumes")
        imgs = sh(["docker", "images", "--format", "{{.Repository}}:{{.Tag}}"])
        if any(line.startswith(f"{self.project}-center:") or line.startswith(f"{self.project}-embedding:") for line in imgs.splitlines()):
            out.append("images")
        return out

    # -- 清理（仅连接器进程；中心栈由 shell 清理） ---------------------------
    def _kill_connector_pid(self, pid_file: Path) -> None:
        """兜底停止后台连接器：校验 /proc/<pid>/cmdline 属于本安装的 Go serve 进程后再终止，避免误杀。"""
        try:
            pid = int(pid_file.read_text(encoding="utf-8", errors="replace").strip().splitlines()[0].strip())
        except Exception:  # noqa: BLE001
            return
        if pid <= 1:
            return
        cmdline = ""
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

    def stop_connector(self, *, capture_log: bool = True) -> None:
        """停止两个连接器实例（若仍存在），并采集其日志；不删除 data/。"""
        for tag, inst in (("a", self.connector_install), ("b", self.connector_install_b)):
            ctl = inst / "connector.sh"
            if ctl.is_file():
                try:
                    subprocess.run(
                        ["bash", str(ctl), "stop"],
                        env=self.connector_env(), stdin=subprocess.DEVNULL,
                        capture_output=True, text=True, timeout=90,
                    )
                except Exception:  # noqa: BLE001
                    pass
            pid_file = inst / ".run" / "connector.pid"
            if pid_file.is_file():
                self._kill_connector_pid(pid_file)
                try:
                    pid_file.unlink()
                except OSError:
                    pass
            if capture_log:
                existing = {lbl for lbl, _, _ in self.captures}
                for filename in ("connector.out.log", "connector.err.log"):
                    p = inst / "logs" / filename
                    if not p.is_file():
                        continue
                    lbl = f"connector:{tag}:{filename}"
                    if lbl in existing:
                        continue
                    try:
                        os.chmod(p, 0o600)
                        self.capture(lbl, p.read_text(encoding="utf-8", errors="replace"))
                    except OSError:
                        pass

    def artifact_summary(self) -> dict:
        return {
            "center_package": mask_path(self.center_package),
            "center_version": self.release_info.get("release_version", ""),
            "center_app_version": self.release_info.get("version", ""),
            "center_commit": self.release_info.get("commit", ""),
            "center_sha256": H.sha256_file(self.center_package) if self.center_package.is_file() else "",
            "connector_linux": mask_path(self.connector_linux),
            "connector_linux_sha256": H.sha256_file(self.connector_linux) if self.connector_linux.is_file() else "",
            "connector_windows": mask_path(self.connector_windows),
            "connector_windows_sha256": H.sha256_file(self.connector_windows) if self.connector_windows.is_file() else "",
            "connector_release": self.connector_release.get("release_version", ""),
            "connector_app_version": self.connector_release.get("version", ""),
            "connector_commit": self.connector_release.get("commit", ""),
            "windows_structure": self.windows_info,
        }


# ---------------------------------------------------------------------------
# 预检
# ---------------------------------------------------------------------------
def preflight(ctx: DeployCtx) -> None:
    with ctx.suite.case("0.1", "预检：离线镜像包/连接器包/Windows 产物、端口空闲、无本项目残留"):
        for p in (ctx.center_package, ctx.connector_linux, ctx.connector_windows):
            must(p.is_file() and p.stat().st_size > 0, f"缺少产物: {mask_path(p)}")
        must(H.port_is_free(ctx.center_port), f"中心端口 {ctx.center_port} 已被占用；请使用 --center-port 指定空闲端口")
        must(H.port_is_free(ctx.connector_port), f"连接器端口 {ctx.connector_port} 已被占用；请使用 --connector-port 指定空闲端口")
        must(H.port_is_free(ctx.connector_mcp_port),
             f"默认 MCP 端口 {ctx.connector_mcp_port}（连接器端口 + 1）已被占用；请先释放该端口")
        stale = ctx.stale_resources()
        must(not stale, f"检测到 {ctx.project} 残留资源（{', '.join(stale)}）；请先清理或加 --reset-stale")

        # 解压中心离线镜像安装/更新包
        dst = ctx.work / "center-pkg"
        if dst.exists():
            shutil.rmtree(dst)
        dst.mkdir(parents=True)
        proc = ctx.run("preflight:untar-center-package", ["tar", "-xzf", str(ctx.center_package), "-C", str(dst)], timeout=120)
        must(proc.returncode == 0, "解压中心离线镜像包失败")
        tops = [p for p in dst.iterdir() if p.is_dir()]
        must(len(tops) == 1, "中心离线镜像包顶层目录不唯一")
        ctx.center_pkg_dir = tops[0]
        ctx.center_script = ctx.center_pkg_dir / "install-center.sh"
        must(ctx.center_script.is_file(), "中心离线镜像包缺少 install-center.sh")
        must((ctx.center_pkg_dir / "RELEASE-INFO").is_file(), "中心离线镜像包缺少 RELEASE-INFO")
        must((ctx.center_pkg_dir / "images" / "manifest.env").is_file(), "中心离线镜像包缺少 images/manifest.env")
        for rel in ("images/center.tar", "images/embedding.tar", "images/db.tar"):
            mp = ctx.center_pkg_dir / rel
            must(mp.is_file() and mp.stat().st_size > 0, f"中心离线镜像包缺少镜像文件 {rel}")
        manifest = H.load_env_file(ctx.center_pkg_dir / "images" / "manifest.env")
        for key in ("IMAGE_ARCH", "IMAGE_CENTER_NAME", "IMAGE_EMBEDDING_NAME", "IMAGE_DB_NAME",
                    "IMAGE_CENTER_FILE", "IMAGE_EMBEDDING_FILE", "IMAGE_DB_FILE"):
            must(bool(manifest.get(key)), f"中心离线镜像清单缺少 {key}")
        for forbidden in ("src", "web", "spec", "tests", "go.mod", "go.sum", ".dockerignore",
                          "README.md", "AGENTS.md", "docker/center.Dockerfile"):
            must(not (ctx.center_pkg_dir / forbidden).exists(), f"中心离线镜像包不应包含源码/构建文件: {forbidden}")
        ctx.release_info = H.load_env_file(ctx.center_pkg_dir / "RELEASE-INFO")
        expect(ctx.release_info.get("name") == "feedstock-center", "RELEASE-INFO name 非 feedstock-center")
        expect_eq(ctx.release_info.get("pattern"), "offline-images", "RELEASE-INFO pattern 非 offline-images")
        expect_eq(manifest.get("IMAGE_CENTER_NAME", "").split(":")[0], "feedstock-center", "离线镜像清单中心镜像名异常")
        expect_eq(manifest.get("IMAGE_ARCH"), "linux/amd64" if os.uname().machine in ("x86_64", "amd64") else "linux/arm64", "离线镜像架构与主机不一致")
        commit = ctx.release_info.get("commit", "").lower()
        must(bool(re.match(r"^[0-9a-f]{40}$", commit)), "RELEASE-INFO commit 非 40 位 SHA-1")
        center_app_version = (ROOT / "src" / "cmd" / "center" / "VERSION").read_text(encoding="utf-8").strip()
        expect_eq(ctx.release_info.get("version"), center_app_version, "RELEASE-INFO 应用版本与 VERSION 一致")
        expect_eq(ctx.release_info.get("release_version"), f"{center_app_version}-{commit[:9]}", "RELEASE-INFO 发布版本与 commit 不一致")

        # 解压 Linux 连接器包：顶层 8 文件（安装器/薄控制入口/两 Go 二进制/config/README/RELEASE-INFO/
        # SHA256SUMS）；不含 Node/源码/旧 helper/旧二进制/实现文档。包内容由 scripts/check-connector-package.py 复核。
        ldst = ctx.work / "connector-pkg"
        if ldst.exists():
            shutil.rmtree(ldst)
        ldst.mkdir(parents=True)
        proc = ctx.run("preflight:untar-connector-linux", ["tar", "-xzf", str(ctx.connector_linux), "-C", str(ldst)], timeout=120)
        must(proc.returncode == 0, "解压 Linux 连接器包失败")
        ltops = [p for p in ldst.iterdir() if p.is_dir()]
        must(len(ltops) == 1, "Linux 连接器包顶层目录不唯一")
        ctx.connector_pkg_dir = ltops[0]
        lfiles = {
            p.relative_to(ctx.connector_pkg_dir).as_posix()
            for p in ctx.connector_pkg_dir.rglob("*") if p.is_file()
        }
        expect_eq(lfiles, set(H.LINUX_STANDALONE_FILES), "Linux 独立包顶层文件清单（8 文件）")
        expect_eq(len(lfiles), 8, "Linux 独立包文件数应为 8")
        for exe in ("install-connector.sh", "connector.sh", "feedstock-connector", "feedstock-connector-agent"):
            must(os.access(ctx.connector_pkg_dir / exe, os.X_OK), f"Linux 连接器包 {exe} 不可执行")
        for old_bin in OLD_CONNECTOR_BINS:
            expect(not (ctx.connector_pkg_dir / old_bin).exists(), f"Linux 连接器包不应包含旧二进制 {old_bin}")
        ctx.connector_bin = ctx.connector_pkg_dir / "feedstock-connector"
        pkg_gate = ctx.run(
            "preflight:check-connector-package-linux",
            ["python3", str(ROOT / "scripts" / "check-connector-package.py"),
             "--archive", str(ctx.connector_linux), "--platform", "linux",
             "--require-binaries", "--require-sha256sums"],
            timeout=180,
        )
        expect_eq(pkg_gate.returncode, 0,
                  f"Linux 连接器包门禁失败: {last_lines((pkg_gate.stderr or '') + (pkg_gate.stdout or ''), 12)}")
        try:
            H.verify_sha256sums_dir(ctx.connector_pkg_dir)
        except ValueError as exc:
            raise FatalError(f"Linux 连接器包 SHA256SUMS 校验失败: {exc}")
        ctx.connector_release = H.load_env_file(ctx.connector_pkg_dir / "RELEASE-INFO")
        connector_app_version = H.connector_app_version(ROOT)
        project_version = (ROOT / "VERSION").read_text(encoding="utf-8").strip()
        try:
            H.validate_release_info(
                ctx.connector_release, pattern="standalone", platform="linux-x86_64",
                app_version=connector_app_version, project_version=project_version,
            )
        except ValueError as exc:
            raise FatalError(f"Linux 连接器包 RELEASE-INFO 校验失败: {exc}")

        # Windows 包：只做结构/完整性/编码/PE 与模板检查，不在 Linux 上执行；原生行为保留人工验收。
        ctx.windows_info = H.inspect_zip(ctx.connector_windows, sorted(H.WINDOWS_PACKAGE_FILES))
        win_names = set(ctx.windows_info["names"])
        wroot = ctx.windows_info["root"]
        expect_eq(len(H.WINDOWS_PACKAGE_FILES), 19, "Windows 包文件数应为 19")
        expect_eq(len(win_names), len(H.WINDOWS_PACKAGE_FILES), "Windows 包文件数量（19 文件）")
        expect_eq(win_names, {f"{wroot}/{n}" for n in H.WINDOWS_PACKAGE_FILES}, "Windows 包文件清单")
        expect(ctx.windows_info["sha256"] and len(ctx.windows_info["sha256"]) == 64, "Windows 包 sha256 非法")
        win_gate = ctx.run(
            "preflight:check-connector-package-windows",
            ["python3", str(ROOT / "scripts" / "check-connector-package.py"),
             "--archive", str(ctx.connector_windows), "--platform", "windows",
             "--require-binaries", "--require-sha256sums"],
            timeout=180,
        )
        expect_eq(win_gate.returncode, 0,
                  f"Windows 连接器包门禁失败: {last_lines((win_gate.stderr or '') + (win_gate.stdout or ''), 12)}")
        try:
            H.verify_sha256sums_zip(ctx.connector_windows, wroot)
        except ValueError as exc:
            raise FatalError(f"Windows 连接器包 SHA256SUMS 校验失败: {exc}")
        enc_issues = H.windows_script_encoding_issues(ctx.connector_windows, wroot)
        expect(not enc_issues, f"Windows 包脚本编码问题: {enc_issues[:6]}")
        for exe in ("feedstock-connector.exe", "feedstock-connector-agent.exe"):
            head = H.zip_entry_bytes(ctx.connector_windows, f"{wroot}/bin/{exe}")[:0x400]
            expect(H.verify_pe_header(head), f"Windows 包 bin/{exe} 不是合法 PE 文件")
        for old_bin in OLD_CONNECTOR_BINS:
            expect(f"{wroot}/bin/{old_bin}.exe" not in win_names, f"Windows 包不应包含旧二进制 {old_bin}.exe")
        win_release = H.read_zip_release_info(ctx.connector_windows, wroot)
        try:
            H.validate_release_info(
                win_release, pattern="windows", platform="windows-x64",
                app_version=connector_app_version, project_version=project_version,
            )
        except ValueError as exc:
            raise FatalError(f"Windows 连接器包 RELEASE-INFO 校验失败: {exc}")
        expect_eq(win_release.get("commit"), ctx.connector_release.get("commit"),
                  "Windows/Linux 包 RELEASE-INFO commit 应一致")
        expect_eq(win_release.get("release_version"), ctx.connector_release.get("release_version"),
                  "Windows/Linux 包 RELEASE-INFO release_version 应一致")

        # 连接器包 commit 与当前 HEAD 的关系：安装相关 Go 源/脚本任一变化都视为旧包。
        head = subprocess.run(["git", "-C", str(ROOT), "rev-parse", "HEAD"], capture_output=True, text=True, timeout=30)
        pkg_commit = ctx.connector_release.get("commit", "")
        ctx.artifact_summary()  # 填充/验证哈希读取
        if head.returncode == 0 and pkg_commit:
            diff = subprocess.run(
                ["git", "-C", str(ROOT), "diff", "--quiet", pkg_commit, "HEAD", "--", *H.CONNECTOR_PACKAGE_INPUT_PATHS],
                capture_output=True, timeout=30,
            )
            dirty = subprocess.run(
                ["git", "-C", str(ROOT), "status", "--porcelain", "--", *H.CONNECTOR_PACKAGE_INPUT_PATHS],
                capture_output=True, text=True, timeout=30,
            )
            expect(
                diff.returncode == 0 and not dirty.stdout.strip(),
                "连接器包基于旧实现（安装相关 Go 源码/脚本与包内 commit 不一致）；请重建连接器包",
            )

        # 记录预检摘要（非秘密；不写日志文件内容）。
        summary = {
            "center_version": ctx.release_info.get("release_version"),
            "center_app_version": ctx.release_info.get("version"),
            "center_commit": ctx.release_info.get("commit"),
            "connector_release": ctx.connector_release.get("release_version"),
            "connector_app_version": ctx.connector_release.get("version"),
            "connector_commit": ctx.connector_release.get("commit"),
            "connector_linux_sha256": H.sha256_file(ctx.connector_linux),
            "connector_linux_files": len(lfiles),
            "connector_windows_sha256": ctx.windows_info.get("sha256"),
            "windows_entries": ctx.windows_info.get("entries"),
            "center_port": ctx.center_port,
            "connector_port": ctx.connector_port,
            "project": ctx.project,
        }
        ctx.capture("preflight:summary", json.dumps(summary, ensure_ascii=False, indent=2))
        print(f"  产物: center={summary['center_version']} connector={summary['connector_release']} "
              f"windows_entries={summary['windows_entries']}", flush=True)


# ---------------------------------------------------------------------------
# 阶段 1：中心安装 + 布局/证书/密码/签发开启
# ---------------------------------------------------------------------------
def run_installer(ctx: DeployCtx, label: str, args: list[str], *, timeout: float = 1500,
                  env_overrides: dict[str, str] | None = None) -> subprocess.CompletedProcess:
    cmd = ["bash", str(ctx.center_script), "--non-interactive", *args]
    env = ctx.docker_env()
    if env_overrides:
        env.update(env_overrides)
    return ctx.run(label, cmd, cwd=ctx.center_pkg_dir, timeout=timeout, env=env)


def install_base_args(ctx: DeployCtx, install_dir: Path, *, issuance: str, tls_mode: str = "self-signed",
                      extra: list[str] | None = None,
                      port: int | None = None, trust: str = "no") -> list[str]:
    args = [
        "--install-dir", str(install_dir),
        "--host", ctx.access_host,
        "--port", str(port if port is not None else ctx.center_port),
        "--project-name", ctx.project,
        "--network", ctx.project,
        "--admin-user", "admin",
        "--tls-mode", tls_mode,
        "--issuance", issuance,
        "--health-timeout", "300",
    ]
    if trust == "no":
        args.append("--no-trust-system-ca")
    elif trust == "yes":
        args.append("--trust-system-ca")
    if extra:
        args.extend(extra)
    return args


def assert_state_identity(ctx: DeployCtx, state: dict[str, str], stage: str) -> None:
    expect_eq(state.get("PROJECT_NAME"), ctx.project, f"{stage} PROJECT_NAME")
    expect_eq(state.get("COMPOSE_NETWORK"), ctx.project, f"{stage} COMPOSE_NETWORK")
    expect_eq(state.get("CENTER_PORT"), str(ctx.center_port), f"{stage} CENTER_PORT")
    expect_eq(state.get("ACCESS_HOST"), ctx.access_host, f"{stage} ACCESS_HOST")
    expect_eq(state.get("WEB_ORIGIN"), ctx.web_origin, f"{stage} WEB_ORIGIN")
    expect_eq(state.get("SOURCE_VERSION"), ctx.release_info.get("release_version"), f"{stage} SOURCE_VERSION")
    expect_eq(state.get("SOURCE_APP_VERSION"), ctx.release_info.get("version"), f"{stage} SOURCE_APP_VERSION")
    expect_eq(state.get("SOURCE_COMMIT"), ctx.release_info.get("commit"), f"{stage} SOURCE_COMMIT")


def assert_cert_layout(ctx: DeployCtx, stage: str) -> None:
    certs = ctx.install_dir / "app" / "tmp" / "certs"
    for name in ("ca.crt", "center.crt", "center.key"):
        expect((certs / name).is_file(), f"{stage} 缺少证书文件 {name}")
    expect_eq(H.mode_of(certs), 0o750, f"{stage} 证书目录权限")
    expect_eq(H.mode_of(certs / "ca.crt"), 0o644, f"{stage} ca.crt 权限")
    expect_eq(H.mode_of(certs / "center.crt"), 0o644, f"{stage} center.crt 权限")
    expect_eq(H.mode_of(certs / "center.key"), 0o640, f"{stage} center.key 权限")
    expect_eq(os.stat(certs / "center.key").st_gid, os.getgid(), f"{stage} center.key 属组应为 HOST_GID")


def assert_health(ctx: DeployCtx, ca_path: Path, stage: str) -> None:
    r = http_request(ctx.web_origin + "/api/v1/health", "GET", ca=str(ca_path), timeout=15)
    expect_status(r, 200, label=f"{stage} health")
    expect_eq((r.data or {}).get("status"), "ok", f"{stage} health.status")


def assert_center_cert_and_ca(ctx: DeployCtx, ca_path: Path, expected_fp: str, stage: str,
                              *, ca_cn: str, org: bool = False) -> None:
    expect(H.HEX64_RE.match(expected_fp) is not None, f"{stage} CA 指纹格式非法")
    expect_eq(H.cert_fingerprint(ca_path), expected_fp, f"{stage} 本地 CA 指纹")
    subject = H.cert_subject(ca_path)
    expect(ca_cn in subject, f"{stage} CA subject 缺少 {ca_cn}: {subject.strip()}")
    expect("feedstock Test CA" not in subject, f"{stage} 不应使用仓库固定测试 CA")
    expect(H.cert_is_ca(ca_path), f"{stage} 部署 CA 不是 CA 证书")
    expect(H.cert_valid_now(ca_path), f"{stage} 部署 CA 不在有效期内")
    center_crt = ctx.install_dir / "app" / "tmp" / "certs" / "center.crt"
    center_key = ctx.install_dir / "app" / "tmp" / "certs" / "center.key"
    expect(H.cert_valid_now(center_crt), f"{stage} 中心证书不在有效期内")
    expect(H.key_matches_cert(center_crt, center_key), f"{stage} 中心证书与私钥不匹配")
    dns, ips = H.cert_san(center_crt)
    expect("localhost" in dns, f"{stage} 中心证书 SAN 缺少 DNS:localhost（实际 dns={sorted(dns)}）")
    expect("center.feedstock.internal" in dns, f"{stage} 中心证书 SAN 缺少 DNS:center.feedstock.internal（实际 dns={sorted(dns)}）")
    expect("127.0.0.1" in ips, f"{stage} 中心证书 SAN 缺少 IP:127.0.0.1（实际 ip={sorted(ips)}）")
    expect(ctx.access_host in ips or ctx.access_host in dns, f"{stage} 中心证书 SAN 缺少访问主机 {ctx.access_host}")
    ok, out = H.verify_cert_chain(ca_path, center_crt, hostname="localhost", ip=ctx.access_host)
    expect(ok, f"{stage} 中心证书链校验失败: {out[:200]}")


def assert_public_ca(ctx: DeployCtx, ca_path: Path, expected_fp: str, stage: str) -> None:
    r = http_request(ctx.web_origin + "/api/v1/ca", "GET", headers={"Accept": "*/*"}, ca=str(ca_path), timeout=15)
    expect_status(r, 200, label=f"{stage} GET /api/v1/ca")
    ct = (r.headers.get("Content-Type") or "").lower()
    expect(ct.startswith("application/pem-certificate-chain"), f"{stage} /ca Content-Type 非 pem-certificate-chain: {ct}")
    cc = (r.headers.get("Cache-Control") or "").lower()
    expect("no-store" in cc, f"{stage} /ca Cache-Control 非 no-store: {cc}")
    hdr_fp = (r.headers.get("X-Feedstock-CA-SHA256") or "").strip().lower()
    expect_eq(hdr_fp, expected_fp, f"{stage} /ca X-Feedstock-CA-SHA256")
    expect(r.raw.startswith(b"-----BEGIN CERTIFICATE-----"), f"{stage} /ca 响应体不是 PEM 证书")
    expect(b"PRIVATE KEY" not in r.raw, f"{stage} /ca 响应体包含 PRIVATE KEY")
    body_fp = H.cert_fingerprint_pem(r.raw)
    expect_eq(body_fp, expected_fp, f"{stage} /ca 响应体首张证书指纹")


def assert_embedded_web(ctx: DeployCtx, ca_path: Path, stage: str) -> None:
    """确认中心在无外置 web/dist 的运行镜像中仍通过嵌入资源提供 SPA 与静态资源。"""
    r = http_request(ctx.web_origin + "/", "GET", headers={"Accept": "text/html"}, ca=str(ca_path), timeout=15)
    expect_status(r, 200, label=f"{stage} GET /")
    html = r.raw.decode("utf-8", errors="replace")
    m = re.search(r"/assets/index-[A-Za-z0-9_-]+\.js", html)
    expect(m is not None, f"{stage} 中心首页未引用 /assets/index-*.js（Web 未内嵌或资源缺失）")
    cc = (r.headers.get("Cache-Control") or "").lower()
    expect("no-cache" in cc, f"{stage} 首页 Cache-Control 应含 no-cache: {cc}")
    js_path = m.group(0)
    js = http_request(ctx.web_origin + js_path, "GET", headers={"Accept": "*/*"}, ca=str(ca_path), timeout=15)
    expect_status(js, 200, label=f"{stage} GET {js_path}")
    ct = (js.headers.get("Content-Type") or "").lower()
    expect("javascript" in ct, f"{stage} 嵌入 JS Content-Type 非 javascript: {ct}")
    expect(len(js.raw) > 0, f"{stage} 嵌入 JS 资源为空")
    head = http_request(ctx.web_origin + "/", "HEAD", ca=str(ca_path), timeout=15)
    expect_status(head, 200, label=f"{stage} HEAD /")
    spa = http_request(ctx.web_origin + "/discover/projects/00000000-0000-0000-0000-000000000000", "GET",
                       headers={"Accept": "text/html"}, ca=str(ca_path), timeout=15)
    expect_status(spa, 200, label=f"{stage} SPA fallback")
    expect("/assets/index-" in spa.raw.decode("utf-8", errors="replace"), f"{stage} SPA fallback 未返回 index.html")


def assert_minimal_runtime_image(ctx: DeployCtx, stage: str) -> None:
    """确认中心运行镜像/容器无 Node、无外置 web/dist 与源码，且含 CA 证书与直连二进制入口。"""
    state = H.load_env_file(ctx.install_dir / "install.env")
    image = f"{ctx.project}-center:{state.get('SOURCE_VERSION')}"
    env = ctx.docker_env()
    user = subprocess.run(["docker", "image", "inspect", "-f", "{{.Config.User}}", image],
                          env=env, capture_output=True, text=True, timeout=30)
    expect_eq(user.returncode, 0, f"{stage} docker image inspect {image}")
    expect_eq((user.stdout or "").strip(), "10001:10001", f"{stage} 中心镜像默认运行用户应为 10001:10001")
    ep = subprocess.run(["docker", "image", "inspect", "-f", "{{json .Config.Entrypoint}}", image],
                        env=env, capture_output=True, text=True, timeout=30)
    expect_eq((ep.stdout or "").strip(), '["/usr/local/bin/feedstock-center"]', f"{stage} 中心镜像应直接以二进制为 entrypoint")
    chk = ctx.run(
        f"{stage}:minimal-runtime-image",
        ["docker", "run", "--rm", "--network", "none", "--entrypoint", "sh", image, "-c",
         "if command -v node >/dev/null 2>&1; then echo node-found; exit 1; fi; "
         "if command -v npm >/dev/null 2>&1; then echo npm-found; exit 1; fi; "
         "if [ -e /app/web/dist ] || [ -e /app/src ]; then echo external-web-or-source; exit 1; fi; "
         "test -s /etc/ssl/certs/ca-certificates.crt; test -x /usr/local/bin/feedstock-center"],
        timeout=60,
    )
    expect_eq(chk.returncode, 0, f"{stage} 中心运行镜像应无 Node/外置 Web/源码且含 CA 证书与二进制")
    c = ctx.compose(
        ctx.install_dir,
        ["exec", "-T", "center", "sh", "-c",
         "if command -v node >/dev/null 2>&1; then exit 1; fi; "
         "if command -v npm >/dev/null 2>&1; then exit 1; fi; "
         "test ! -e /app/web/dist && test ! -e /app/src && test -s /etc/ssl/certs/ca-certificates.crt"],
        f"{stage}:container-minimal-runtime",
    )
    expect_eq(c.returncode, 0, f"{stage} 运行中 center 容器应无 Node/外置 Web/源码且含 CA 证书")


def assert_container_mounts(ctx: DeployCtx, stage: str, *, issuance_enabled: bool) -> tuple[str, dict[str, str]]:
    cid = ctx.center_cid(ctx.install_dir)
    must(bool(cid), f"{stage} 未找到 center 容器")
    mounts = ctx.docker_inspect(cid, "{{range .Mounts}}{{.Destination}}={{.RW}} {{end}}")
    expect("/certs/ca.crt=false " in mounts, f"{stage} /certs/ca.crt 未只读挂载: {mounts}")
    expect("/certs/center.crt=false " in mounts, f"{stage} /certs/center.crt 未只读挂载")
    expect("/certs/center.key=false " in mounts, f"{stage} /certs/center.key 未只读挂载")
    env_raw = ctx.docker_inspect(cid, "{{range .Config.Env}}{{println .}}{{end}}")
    env = {}
    for line in env_raw.splitlines():
        if "=" in line:
            k, v = line.split("=", 1)
            if k.startswith("CONNECTOR_"):
                env[k] = v
    if issuance_enabled:
        expect("/certs/deploy-ca.key=false " in mounts, f"{stage} CA 私钥未只读挂载: {mounts}")
        expect("/certs/deploy-ca.crt=false " in mounts, f"{stage} CA 证书未只读挂载到 deploy-ca.crt")
        expect_eq(env.get("CONNECTOR_CA_CERT_FILE"), "/certs/deploy-ca.crt", f"{stage} CONNECTOR_CA_CERT_FILE")
        expect_eq(env.get("CONNECTOR_CA_KEY_FILE"), "/certs/deploy-ca.key", f"{stage} CONNECTOR_CA_KEY_FILE")
        chk = ctx.compose(
            ctx.install_dir,
            ["exec", "-T", "center", "sh", "-c",
             "test -r /certs/deploy-ca.key && test ! -w /certs/deploy-ca.key && test -r /certs/deploy-ca.crt && test -r /certs/center.key && test -r /certs/ca.crt && test ! -e /certs/ca.key"],
            f"{stage}:container-ca-key-check",
        )
        expect_eq(chk.returncode, 0, f"{stage} 容器内 CA 私钥/证书可读且只读检查失败")
    else:
        expect("/certs/deploy-ca.key" not in mounts, f"{stage} 未启用签发却挂载了 CA 私钥: {mounts}")
        expect("/certs/ca.key" not in mounts, f"{stage} 未启用签发却挂载了 ca.key: {mounts}")
        expect_eq(env.get("CONNECTOR_CA_KEY_FILE", ""), "", f"{stage} 未启用签发时 CONNECTOR_CA_KEY_FILE 应为空")
        expect_eq(env.get("CONNECTOR_CA_CERT_FILE"), "/certs/ca.crt", f"{stage} 未启用签发时 CONNECTOR_CA_CERT_FILE")
        chk = ctx.compose(
            ctx.install_dir,
            ["exec", "-T", "center", "sh", "-c",
             "test ! -e /certs/deploy-ca.key && test ! -e /certs/ca.key && test -r /certs/ca.crt && test -r /certs/center.key"],
            f"{stage}:container-no-ca-key-check",
        )
        expect_eq(chk.returncode, 0, f"{stage} 未启用签发时容器内仍存在 CA 私钥或 CA 证书不可读")
    chk = ctx.compose(
        ctx.install_dir,
        ["exec", "-T", "center", "/usr/local/bin/feedstock-center", "serve", "--config-check"],
        f"{stage}:config-check",
        scan=True,
    )
    expect_eq(chk.returncode, 0, f"{stage} center serve --config-check 失败")
    return cid, env


def collect_stage(ctx: DeployCtx, stage: str, install_dir: Path, *, expect_healthy: bool = True) -> dict:
    """采集安装信息、center.sh ca/info/status 输出、安装日志与容器日志（供扫描）。"""
    info_txt = (install_dir / "install-info.txt").read_text(encoding="utf-8", errors="replace")
    state_txt = (install_dir / "install.env").read_text(encoding="utf-8", errors="replace")
    ctx.capture(f"{stage}:install-info.txt", info_txt)
    ctx.capture(f"{stage}:install.env", state_txt)
    ca_proc = ctx.center_sh(install_dir, "ca", label=f"{stage}:center.sh-ca")
    expect_eq(ca_proc.returncode, 0, f"{stage} center.sh ca 退出码")
    ca = parse_kv(ca_proc.stdout)
    info_proc = ctx.center_sh(install_dir, "info", label=f"{stage}:center.sh-info")
    expect_eq(info_proc.returncode, 0, f"{stage} center.sh info 退出码")
    status_proc = ctx.center_sh(install_dir, "status", label=f"{stage}:center.sh-status", timeout=120)
    if expect_healthy:
        expect_eq(status_proc.returncode, 0, f"{stage} center.sh status 非零（中心不健康）")
        expect("中心健康" in (status_proc.stdout + status_proc.stderr), f"{stage} center.sh status 未报告中心健康")
    # 安装日志（含 install-*.log / center-up-*.log）
    log_dir = install_dir / "app" / "tmp" / "logs"
    if log_dir.is_dir():
        for p in sorted(log_dir.iterdir()):
            if p.is_file():
                try:
                    text = p.read_text(encoding="utf-8", errors="replace")
                except OSError:
                    continue
                ctx.capture(f"{stage}:install-log:{p.name}", text)
    # 容器日志（当前容器；center/db/embedding）
    logs_proc = ctx.compose(install_dir, ["logs", "--no-color", "center", "db", "embedding"], f"{stage}:compose-logs", timeout=180, scan=True)
    expect_eq(logs_proc.returncode, 0, f"{stage} docker compose logs 退出码")
    return {"info": info_txt, "state": state_txt, "ca": ca, "info_proc": info_proc, "status_proc": status_proc}


def phase_install(ctx: DeployCtx) -> None:
    # 错误路径：端口占用
    with ctx.suite.case("1.1", "错误路径：安装端口被占用时非零退出、诊断明确且不创建项目资源"):
        busy = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        busy.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        busy.bind(("127.0.0.1", 0))
        busy.listen(1)
        busy_port = busy.getsockname()[1]
        try:
            proc = run_installer(
                ctx,
                "install-port-conflict",
                install_base_args(ctx, ctx.work / "install-port-conflict", issuance="off",
                                  port=busy_port),
                timeout=300,
            )
        finally:
            busy.close()
        out = (proc.stdout or "") + "\n" + (proc.stderr or "")
        expect(proc.returncode != 0, f"端口占用时安装器应非零退出，实际 rc={proc.returncode}")
        expect(str(busy_port) in out and "端口" in out and "占用" in out, "端口占用诊断应说明端口与占用原因")
        expect(not ctx.stale_resources(), f"端口占用失败后不应创建项目资源: {ctx.stale_resources()}")
        # 输出不得含秘密/token/私钥标记（此时尚未产生秘密，仅兜底模式）。
        hits = H.scan_text(out, {}, H.PATTERNS_DEFAULT)
        expect(not hits, f"端口占用诊断命中敏感模式: {sorted(hits)}")

    # 正常安装（启用签发）
    with ctx.suite.case("1.2", "从离线镜像包非交互安装中心（自签部署 CA + 启用签发，加载包内镜像）"):
        proc = run_installer(
            ctx,
            "install-main",
            install_base_args(ctx, ctx.install_dir, issuance="on"),
            timeout=1800,
        )
        if proc.returncode != 0:
            raise FatalError(f"安装失败: {ctx.fail_tail('install-main', proc, 40)}")
        iout = (proc.stdout or "") + "\n" + (proc.stderr or "")
        expect("系统信任" in iout and "跳过" in iout, "中心安装输出应说明系统信任已跳过（--no-trust-system-ca）")
        expect("--no-trust-system-ca" in iout, "中心安装输出应说明跳过原因 --no-trust-system-ca")
        expect("手工命令" in iout or "ca trust" in iout, "中心安装输出应给出手工信任命令提示")
        ctx.scan_text_secrets("install-main", iout)
        expect(ctx.install_dir.is_dir(), "安装目录未创建")
        expect((ctx.install_dir / "center.sh").is_file(), "缺少 center.sh 管理入口")
        expect((ctx.install_dir / "app" / "docker" / "compose.connector-ca.yaml").is_file(), "缺少启用签发的 Compose 覆盖文件")
        expect((ctx.install_dir / "app" / "docker" / "compose.ca-only.generated.yaml").exists() is False, "启用签发时不应生成 CA-only 覆盖文件")

    with ctx.suite.case("1.3", "安装目录布局、权限、独立 Compose 项目/网络/卷与隔离"):
        state = H.load_env_file(ctx.install_dir / "install.env")
        ctx.state_main = state
        assert_state_identity(ctx, state, "主安装")
        expect_eq(state.get("TLS_MODE"), "self-signed", "主安装 TLS_MODE")
        expect_eq(state.get("ISSUANCE_ENABLED"), "1", "主安装 ISSUANCE_ENABLED")
        expect_eq(state.get("IMAGE_SOURCE"), "package", "主安装 IMAGE_SOURCE 应为 package（离线镜像包）")
        expect_eq(state.get("CA_TRUST_STATE"), "skipped", "主安装 install.env CA_TRUST_STATE")
        expect("deploy-ca.crt" in state.get("CA_TRUST_STORE", ""), "主安装跳过时 CA_TRUST_STORE 记录目标锚文件")
        expect("CA_TRUST_INSTALLED" not in state and "CA_TRUST_FILE" not in state, "主安装 install.env 不应再写旧信任字段")
        info_txt = (ctx.install_dir / "install-info.txt").read_text(encoding="utf-8", errors="replace")
        expect("系统信任" in info_txt and "跳过" in info_txt, "install-info.txt 应说明系统信任已跳过")
        assert_cert_layout(ctx, "主安装")
        ca_key = ctx.install_dir / "app" / "tmp" / "certs" / "ca.key"
        expect(ca_key.is_file(), "启用签发时缺少 ca.key")
        expect_eq(H.mode_of(ca_key), 0o640, "启用签发时 ca.key 权限")
        expect_eq(os.stat(ca_key).st_gid, os.getgid(), "ca.key 属组应为 HOST_GID")
        expect_eq(H.mode_of(ctx.install_dir / "center.env"), 0o600, "center.env 权限")
        expect_eq(H.mode_of(ctx.install_dir / "install.env"), 0o644, "install.env 权限")
        expect_eq(H.mode_of(ctx.install_dir / "install-info.txt"), 0o644, "install-info.txt 权限")
        expect_eq(H.mode_of(ctx.install_dir / "center.sh"), 0o755, "center.sh 权限")
        # 读 center.env 中的秘密（只登记/供扫描，绝不打印）；并校验已生成。
        env = H.load_env_file(ctx.install_dir / "center.env")
        jwt = env.get("JWT_SECRET", "")
        dbp = env.get("POSTGRES_PASSWORD", "")
        expect(len(jwt) >= 32, "center.env JWT_SECRET 长度不足")
        expect(bool(dbp), "center.env 缺少 POSTGRES_PASSWORD")
        ctx.add_secret("jwt_secret", jwt)
        ctx.add_secret("db_passwords", dbp)
        expect_eq(env.get("ADMIN_USERNAME"), "admin", "center.env ADMIN_USERNAME")
        expect(env.get("ADMIN_INITIAL_PASSWORD", "") == "", "未显式提供时应由中心首次启动生成初始密码（center.env 不应写入明文）")
        # 隔离检查：独立项目/网络/卷/镜像；不得与开发栈/人工验收栈冲突。
        expect(ctx.project not in ("feedstock", "feedstock-demo"), "项目名不得为保留栈")
        expect(ctx.center_port not in (8443, 8543, 9043, 9044, 9045, 9243, 9443, 9543, 9643), "端口不得为保留/开发/验收端口")
        net_owner = subprocess.run(
            ["docker", "network", "inspect", "-f", '{{index .Labels "com.docker.compose.project"}}', ctx.project],
            env=ctx.docker_env(), capture_output=True, text=True, timeout=30,
        )
        expect_eq(net_owner.returncode, 0, "独立 Compose 网络不存在")
        expect_eq((net_owner.stdout or "").strip(), ctx.project, "Compose 网络标签 project")
        for rel in ("data/postgres", "data/center"):
            expect((ctx.install_dir / rel).is_dir(), f"缺少持久化数据目录 {rel}")
        env_data = H.load_env_file(ctx.install_dir / "center.env")
        expect_eq(env_data.get("CENTER_DATA_DIR"), str(ctx.install_dir / "data" / "center"), "center.env CENTER_DATA_DIR")
        expect_eq(env_data.get("CENTER_POSTGRES_DATA_DIR"), str(ctx.install_dir / "data" / "postgres"), "center.env CENTER_POSTGRES_DATA_DIR")
        for img in (f"{ctx.project}-center:{state.get('SOURCE_VERSION')}", f"{ctx.project}-embedding:{state.get('SOURCE_VERSION')}"):
            r = subprocess.run(["docker", "image", "inspect", img], env=ctx.docker_env(), capture_output=True, text=True, timeout=30)
            expect_eq(r.returncode, 0, f"缺少项目镜像 {img}")
        # 非秘密状态文件字段
        info = (ctx.install_dir / "install-info.txt").read_text(encoding="utf-8", errors="replace")
        expect(ctx.web_origin in info, "install-info.txt 缺少访问地址")
        expect("/api/v1/ca" in info, "install-info.txt 缺少公开 CA 地址")
        expect("read-password" in info, "install-info.txt 缺少初始密码读取方式")
        expect("初始密码" in info, "install-info.txt 缺少初始密码说明")

    ca_path = ctx.install_dir / "app" / "tmp" / "certs" / "ca.crt"
    ca_fp = ""
    with ctx.suite.case("1.4", "健康检查、中心证书 SAN 与部署 CA 指纹（本地独立重算）"):
        ca_fp = H.cert_fingerprint(ca_path)
        ctx.ca_fp_main = ca_fp
        ctx.ca_cert_sha_main = H.sha256_file(ca_path)
        assert_health(ctx, ca_path, "主安装")
        assert_center_cert_and_ca(ctx, ca_path, ca_fp, "主安装", ca_cn="feedstock Deployment CA")
        expect_eq(H.load_env_file(ctx.install_dir / "install.env").get("CA_FINGERPRINT"), ca_fp, "install.env CA_FINGERPRINT 与独立指纹不一致")
        info = (ctx.install_dir / "install-info.txt").read_text(encoding="utf-8", errors="replace")
        expect(ca_fp in info, "install-info.txt 未包含 CA 指纹")
        # 记录持久化工作目录标记（重跑保留校验基线）。
        ctx.data_before = host_data_marker(ctx.install_dir)

    with ctx.suite.case("1.5", "公开 CA 下载接口 /api/v1/ca 与安装信息/管理入口输出"):
        collect = collect_stage(ctx, "main", ctx.install_dir)
        ca_info = collect["ca"]
        expect_eq(ca_info.get("CA_CERT"), str(ca_path), "center.sh ca CA_CERT")
        expect_eq(ca_info.get("CA_FINGERPRINT"), ca_fp, "center.sh ca CA_FINGERPRINT")
        expect_eq(ca_info.get("PUBLIC_CA_URL"), ctx.web_origin + "/api/v1/ca", "center.sh ca PUBLIC_CA_URL")
        expect(ca_fp in collect["info"], "install-info.txt 缺少 CA 指纹")
        expect(ca_fp in (collect["info_proc"].stdout + collect["info_proc"].stderr), "center.sh info 未显示 CA 指纹")
        expect("已启用" in (collect["info_proc"].stdout + collect["info_proc"].stderr), "center.sh info 未显示签发已启用")
        assert_public_ca(ctx, ca_path, ca_fp, "主安装")
        assert_embedded_web(ctx, ca_path, "主安装")

    with ctx.suite.case("1.6", "初始密码文件权限 600、显式读取一致，安装输出/日志/信息文件无明文"):
        pw = ctx.read_initial_password(ctx.install_dir)
        ctx.initial_pw = pw
        ctx.initial_pw_hash = H.sha256_bytes(pw.encode("utf-8"))
        ctx.add_secret("passwords", pw)
        container_pw = ctx.container_initial_password(ctx.install_dir)
        expect_eq(H.sha256_bytes(container_pw.encode("utf-8")), ctx.initial_pw_hash, "read-password 与容器内初始密码文件不一致")
        mode = ctx.container_password_mode(ctx.install_dir)
        expect_eq(mode, "600", "容器内 /data/admin-initial-password 权限应为 600")
        # 安装输出、install-info/install.env、安装日志、容器日志、center.sh 输出均不得含明文密码。
        leaks = [label for label, text, _ in ctx.captures if pw in text]
        expect(not leaks, f"初始密码出现在以下输出/日志/信息文件中: {leaks[:6]}")
        info = (ctx.install_dir / "install-info.txt").read_text(encoding="utf-8", errors="replace")
        expect(pw not in info, "install-info.txt 含初始密码明文")
        expect(pw not in (ctx.install_dir / "install.env").read_text(encoding="utf-8", errors="replace"), "install.env 含初始密码明文")

    with ctx.suite.case("1.7", "启用签发：CA 私钥只读挂载进 center、容器内可读、配置自检通过"):
        cid, env = assert_container_mounts(ctx, "主安装", issuance_enabled=True)
        ctx.cid_main = cid
        expect_eq(env.get("CONNECTOR_CERT_ALLOWED_DOMAINS", ""), "feedstock-connector.internal", "默认允许域名应包含连接器自动域名后缀")
        expect_eq(env.get("CONNECTOR_CERT_MAX_SANS", "8"), "8", "默认 max-sans")
        expect_eq(env.get("CONNECTOR_OFFLINE_AFTER", ""), CONNECTOR_OFFLINE_AFTER,
                  "验收栈中心 CONNECTOR_OFFLINE_AFTER 应生效（用于验证 online=false）")
        assert_minimal_runtime_image(ctx, "主安装")

    # 管理员登录/改密、创建数据源账户 alice
    with ctx.suite.case("1.8", "管理员初始密码登录→强制改密→重新登录；创建普通数据源账户 alice 与 bob（bob PAT 用于 L2 申请实栈）"):
        admin_init = Client(ctx.web_origin, ctx.web_origin, ca=str(ca_path), name="admin-init")
        r = admin_init.call("POST", "/auth/login", json_body={"username": "admin", "password": ctx.initial_pw}, origin=True)
        expect_status(r, 200, label="admin 初始登录")
        d = r.data or {}
        expect_eq(d.get("password_change_required"), True, "初始登录 password_change_required")
        expect_eq((d.get("user") or {}).get("is_admin"), True, "admin is_admin")
        expect(bool(admin_init.cookie("feedstock_session")), "登录未设置 feedstock_session cookie")
        rc = admin_init.call(
            "POST", "/auth/password",
            json_body={"current_password": ctx.initial_pw, "new_password": ctx.admin_new_pw},
            origin=True,
        )
        expect_status(rc, 204, label="admin 改密")
        # 旧密码失效
        bad = Client(ctx.web_origin, ctx.web_origin, ca=str(ca_path), name="admin-oldpw")
        r_old = bad.call("POST", "/auth/login", json_body={"username": "admin", "password": ctx.initial_pw}, origin=True)
        expect_problem(r_old, 401, "auth.invalid_credentials", "admin 旧初始密码登录")
        # 新密码重新登录
        admin = Client(ctx.web_origin, ctx.web_origin, ca=str(ca_path), name="admin")
        r_new = admin.call("POST", "/auth/login", json_body={"username": "admin", "password": ctx.admin_new_pw}, origin=True)
        expect_status(r_new, 200, label="admin 新密码登录")
        expect_eq((r_new.data or {}).get("password_change_required"), False, "admin 改密后 password_change_required")
        expect_eq(((r_new.data or {}).get("user") or {}).get("is_admin"), True, "admin 新会话 is_admin")
        ctx.admin_client = admin
        # 创建普通用户 alice（数据源账户）
        ru = admin.call("POST", "/users/create", json_body={"username": "alice", "display_name": "部署验证数据账户"})
        expect_status(ru, 201, label="创建 alice")
        ud = ru.data or {}
        u = ud.get("user") or {}
        expect_eq(u.get("username"), "alice", "alice username")
        expect_eq(u.get("is_admin"), False, "alice is_admin")
        alice_initial = ud.get("initial_password") or ""
        expect(len(alice_initial) >= 8, "alice 初始密码为空或过短")
        ctx.alice_initial_pw = alice_initial
        ctx.alice_user_id = u.get("user_id") or ""
        expect(bool(ctx.alice_user_id), "alice user_id 为空")
        ctx.add_secret("passwords", alice_initial)
        ctx.write_secret("alice-initial-password", alice_initial)
        ctx.write_secret("alice-new-password", ctx.alice_new_pw)
        # 创建普通用户 bob：第二实例的连接器所有者，用于实栈验证 alice 经 MCP 申请 bob 的 L2 原文。
        rb = admin.call("POST", "/users/create", json_body={"username": "bob", "display_name": "部署验证第二数据账户"})
        expect_status(rb, 201, label="创建 bob")
        bd = rb.data or {}
        bu = bd.get("user") or {}
        expect_eq(bu.get("username"), "bob", "bob username")
        expect_eq(bu.get("is_admin"), False, "bob is_admin")
        bob_initial = bd.get("initial_password") or ""
        expect(len(bob_initial) >= 8, "bob 初始密码为空或过短")
        ctx.bob_user_id = bu.get("user_id") or ""
        expect(bool(ctx.bob_user_id), "bob user_id 为空")
        ctx.add_secret("passwords", bob_initial)
        bob_client = Client(ctx.web_origin, ctx.web_origin, ca=str(ca_path), name="bob-init")
        rbl = bob_client.call("POST", "/auth/login", json_body={"username": "bob", "password": bob_initial}, origin=True)
        expect_status(rbl, 200, label="bob 初始登录")
        expect_eq((rbl.data or {}).get("password_change_required"), True, "bob 初始登录 password_change_required")
        rbc = bob_client.call(
            "POST", "/auth/password",
            json_body={"current_password": bob_initial, "new_password": ctx.bob_new_pw}, origin=True,
        )
        expect_status(rbc, 204, label="bob 改密")
        bob_pat = mint_pat_via_oauth(ctx, username="bob", password=ctx.bob_new_pw, name="deploy-e2e-bob")
        ctx.bob_pat = bob_pat
        ctx.add_secret("pats", bob_pat)
        ctx.bob_pat_file = ctx.write_secret("bob-pat", bob_pat)


# ---------------------------------------------------------------------------
# 阶段 2：独立包安装 / 全局 CLI / 启停 / ingest / 检索 / MCP / 下载 / 升级 / 实例选择 / 卸载
# ---------------------------------------------------------------------------
def run_wrapper(ctx: DeployCtx, label: str, args: list[str], *, timeout: float = 180,
                overrides: dict[str, str] | None = None) -> subprocess.CompletedProcess:
    """直接运行解压包顶层的 Go 主二进制（包入口帮助/版本与 bootstrap setup 错误路径）。"""
    must(ctx.connector_bin is not None, "连接器包顶层二进制未初始化")
    return ctx.run_connector(label, [str(ctx.connector_bin), *args], cwd=ctx.work,
                             timeout=timeout, overrides=overrides)


def install_connector(ctx: DeployCtx, label: str, install_dir: Path, *, port: int,
                      cli_dir: Path | None, setup_args: list[str] | None = None,
                      timeout: float = 300, mcp_port: int | None = None, trust: str = "no",
                      env_overrides: dict[str, str] | None = None) -> subprocess.CompletedProcess:
    """调用包顶层 install-connector.sh 非交互安装/升级到隔离安装目录。

    trust: "no" 传 `--no-trust-system-ca`；"yes" 传 `--trust-system-ca`；"none" 不传（默认自动检查，
    用于 fake root 已信任场景）。`env_overrides` 可注入 `CONNECTOR_CA_TRUST_ROOT` 等测试接缝。
    """
    must(ctx.connector_pkg_dir is not None, "连接器包未解压")
    args = [
        "bash", str(ctx.connector_pkg_dir / "install-connector.sh"),
        "--non-interactive",
        "--install-dir", str(install_dir),
        "--port", str(port),
    ]
    if mcp_port is not None:
        args += ["--mcp-port", str(mcp_port)]
    if trust == "no":
        args += ["--no-trust-system-ca"]
    elif trust == "yes":
        args += ["--trust-system-ca"]
    if cli_dir is not None:
        args += ["--cli-dir", str(cli_dir)]
    if setup_args:
        args += ["--", *setup_args]
    return ctx.run_connector(label, args, cwd=ctx.connector_pkg_dir, timeout=timeout, overrides=env_overrides)


def setup_args_for_instance(ctx: DeployCtx, *, pat_file: Path | None = None,
                            password_file: Path | None = None, new_password_file: Path | None = None,
                            port: int | None = None, pat_name: str | None = None) -> list[str]:
    """构造独立包 setup 参数（installer 管理 --install-dir/--listen-port/--storage-dir）。"""
    args = [
        "--center-url", ctx.web_origin,
        "--ca-fingerprint", ctx.ca_fp_main,
        "--listen-host", "127.0.0.1",
        "--heartbeat-interval-ms", CONNECTOR_HEARTBEAT_MS,
    ]
    if password_file is not None:
        args += ["--username", "alice", "--password-file", str(password_file)]
    if new_password_file is not None:
        args += ["--new-password-file", str(new_password_file)]
    if pat_file is not None:
        args += ["--pat-file", str(pat_file)]
    if pat_name:
        args += ["--pat-name", pat_name]
    return args


def free_port_near(start: int) -> int:
    for port in range(start, start + 50):
        if H.port_is_free(port):
            return port
    raise FatalError("未找到空闲端口")


def fake_trust_root(ctx: DeployCtx, name: str, ca_path: Path | str, *, trusted: bool) -> Path:
    return H.make_fake_trust_root(ctx.work / "trust-roots" / name, ca_path, trusted=trusted)


def trust_env(ctx: DeployCtx, root: Path, *, euid: str | None = None,
              fake_sudo_bin: Path | None = None, **extra: str) -> dict[str, str]:
    """构造 fake root / fake sudo 环境，避免自动化验证触碰宿主系统信任。"""
    env = {"CONNECTOR_CA_TRUST_ROOT": str(root)}
    if euid is not None:
        env["CONNECTOR_CA_TRUST_EUID"] = str(euid)
    if fake_sudo_bin is not None:
        env["PATH"] = f"{fake_sudo_bin}:{ctx.connector_env()['PATH']}"
    env.update(extra)
    return env


def parse_json_stdout(proc: subprocess.CompletedProcess, label: str) -> dict:
    text = (proc.stdout or "").strip()
    expect(text != "", f"{label} 未输出 JSON")
    try:
        data = json.loads(text)
    except Exception as exc:  # noqa: BLE001
        raise AssertionError(f"{label} 输出不是合法 JSON（{type(exc).__name__}）")
    expect(isinstance(data, dict), f"{label} 输出不是 JSON 对象")
    return data


def connector_cli(ctx: DeployCtx, label: str, args: list[str], *, timeout: float = 180,
                  scan: bool = True, overrides: dict[str, str] | None = None,
                  cwd: Path | str | None = None) -> subprocess.CompletedProcess:
    """通过 PATH 调用全局 CLI（默认在任意目录 cwd 执行）。"""
    return ctx.run_connector(
        label, ["feedstock-connector", *args],
        cwd=ctx.connector_cwd if cwd is None else cwd,
        timeout=timeout, scan=scan, overrides=overrides,
    )


def assert_agent_output_clean(ctx: DeployCtx, label: str, proc: subprocess.CompletedProcess, *,
                              root: Path | str | None = None) -> None:
    """agent CLI 输出不得含自身凭据/配置/秘密路径/旧命令/旧二进制，也不得含已知业务秘密或原文。"""
    text = (proc.stdout or "") + "\n" + (proc.stderr or "")
    expect(text.strip() != "", f"{label}: agent CLI 输出为空")
    m = AGENT_OWN_FORBIDDEN_RE.search(text)
    expect(not m, f"{label}: agent CLI 输出泄露自身凭据/配置/旧命令内容（模式 {m.group(0) if m else ''!r}）")
    roots = [Path(root)] if root is not None else [ctx.connector_data, ctx.connector_data_b]
    paths: list[str] = []
    for r in roots:
        paths += [str(r), str(r / "secrets"), str(r / "connector.json"), str(r / "secrets" / "pat.txt")]
    for p in paths:
        expect(p not in text, f"{label}: agent CLI 输出不应回显工作根/配置/秘密路径")
    ctx.scan_text_secrets(label, text)


def agent_cli(ctx: DeployCtx, label: str, args: list[str], *, timeout: float = 180,
              cwd: Path | str | None = None, overrides: dict[str, str] | None = None,
              root: Path | str | None = None) -> subprocess.CompletedProcess:
    """通过 PATH 调用宿主机 agent CLI（默认在任意目录 cwd 执行）并做自身凭据/秘密输出扫描。"""
    proc = ctx.run_connector(
        label, ["feedstock-connector-agent", *args],
        cwd=ctx.connector_cwd if cwd is None else cwd,
        timeout=timeout, overrides=overrides,
    )
    assert_agent_output_clean(ctx, label, proc, root=root)
    return proc


def mint_pat_via_oauth(ctx: DeployCtx, *, username: str, password: str, name: str) -> str:
    """登录 → PKCE OAuth → /pats/create 签发临时 PAT（仅返回明文给调用方登记为 secret）。"""
    c = Client(ctx.web_origin, ctx.web_origin, ca=str(ctx.ca_path), name=f"mint-{username}")
    r = c.call("POST", "/auth/login", json_body={"username": username, "password": password}, origin=True)
    expect_status(r, 200, label=f"{username} 登录（签发 PAT）")
    expect_eq((r.data or {}).get("password_change_required"), False, f"{username} 改密后签发 PAT")
    verifier, challenge = pkce_pair()
    redirect = ctx.web_origin + "/oauth/callback"
    ra = c.call(
        "GET", "/oauth/authorize",
        query={
            "response_type": "code", "client_id": "feedstock-web", "redirect_uri": redirect,
            "code_challenge": challenge, "code_challenge_method": "S256", "state": "st-deploy-e2e",
        },
        follow=False,
    )
    expect_eq(ra.status, 302, f"{username} OAuth authorize 状态")
    loc = ra.headers.get("Location") or ""
    code = urllib.parse.parse_qs(urllib.parse.urlparse(loc).query).get("code", [""])[0]
    expect(bool(code), f"{username} OAuth authorize 未返回 code")
    rt = c.call(
        "POST", "/oauth/token",
        form={
            "grant_type": "authorization_code", "code": code, "client_id": "feedstock-web",
            "redirect_uri": redirect, "code_verifier": verifier,
        },
        origin=True,
    )
    expect_status(rt, 200, label=f"{username} OAuth token")
    access_token = (rt.data or {}).get("access_token") or ""
    expect(bool(access_token), f"{username} OAuth token 为空")
    rp = c.call("POST", "/pats/create", json_body={"name": name, "expires_in_days": 1}, bearer=access_token)
    expect_status(rp, 201, label=f"{username} 创建 PAT")
    pat = (rp.data or {}).get("token") or ""
    expect(pat.startswith("fspat_") and len(pat) >= 20, f"{username} PAT 格式异常")
    return pat


def connector_mcp_probe(ctx: DeployCtx, *, which: str = "a", https_old: bool = False) -> M.McpProbe:
    """构造已安装连接器的 MCP 客户端（A：alice 实例；B：bob 实例；默认 HTTP 回环，无需 CA）。

    https_old=True 时返回 HTTPS 连接器端口上的 `/mcp` 客户端，仅用于断言旧端点已移除（404）。
    """
    if which == "b":
        port, mcp_port, pat, ca = ctx.b_port, ctx.b_mcp_port, ctx.bob_pat, ctx.connector_ca_b
    else:
        port, mcp_port, pat, ca = ctx.connector_port, ctx.connector_mcp_port, ctx.alice_pat, ctx.connector_ca
    if https_old:
        return M.McpProbe(f"https://127.0.0.1:{port}/mcp", pat, ca, label=f"{which}-https-old")
    return M.McpProbe(f"http://127.0.0.1:{mcp_port}/mcp", pat, None, label=which)


def captured_text(ctx: DeployCtx, label: str) -> str:
    for lbl, text, _mode in reversed(ctx.captures):
        if lbl == label:
            return text
    raise AssertionError(f"未找到捕获目标: {label}")


def connector_logs_text(ctx: DeployCtx, labels: list[str]) -> str:
    return "\n".join(captured_text(ctx, lbl) for lbl in labels)


def connector_logs_for_tag(ctx: DeployCtx, tag: str) -> str:
    prefix = f"connector:{tag}:"
    return "\n".join(text for lbl, text, _mode in ctx.captures if lbl.startswith(prefix))


def capture_mcp_config(ctx: DeployCtx, label: str, proc: subprocess.CompletedProcess) -> None:
    """登记 `mcp config` 输出：按设计含 PAT，仅内存保留供断言/扫描，落盘副本由 ctx.capture 脱敏。"""
    ctx.captures.append((label, (proc.stdout or "") + "\n--- stderr ---\n" + (proc.stderr or ""), "mcp_config"))
    safe = re.sub(r"[^A-Za-z0-9_.-]+", "_", label)[:80]
    p = ctx.captures_dir / f"{len(ctx.captures):03d}-{safe}.log"
    try:
        p.write_text(ctx.redact((proc.stdout or "") + "\n--- stderr ---\n" + (proc.stderr or "")), encoding="utf-8")
        os.chmod(p, 0o600)
    except OSError:
        pass


def mcp_config_proc(ctx: DeployCtx, label: str, extra_args: list[str] | None = None,
                    overrides: dict[str, str] | None = None,
                    suffix_args: list[str] | None = None) -> subprocess.CompletedProcess:
    """调用全局 CLI `mcp config`（输出含 PAT：不进入普通捕获，统一用 capture_mcp_config 登记）。"""
    args = [*(extra_args or []), "mcp", "config", *(suffix_args or [])]
    proc = connector_cli(ctx, label, args, overrides=overrides, scan=False)
    capture_mcp_config(ctx, label, proc)
    return proc


def mcp_config_json(ctx: DeployCtx, label: str, *, extra_args: list[str] | None = None,
                    overrides: dict[str, str] | None = None) -> subprocess.CompletedProcess:
    return mcp_config_proc(ctx, label, extra_args, overrides=overrides, suffix_args=["--json"])


def mcp_config_client(ctx: DeployCtx, label: str, *, extra_args: list[str] | None = None,
                      overrides: dict[str, str] | None = None) -> subprocess.CompletedProcess:
    return mcp_config_proc(ctx, label, extra_args, overrides=overrides, suffix_args=["--client"])


def parse_mcp_config_output(ctx: DeployCtx, label: str, proc: subprocess.CompletedProcess) -> dict:
    expect_eq(proc.returncode, 0, f"{label} 退出码")
    expect_eq((proc.stderr or "").strip(), "", f"{label} stderr 应为空（stdout 仅 JSON）")
    data = parse_json_stdout(proc, label)
    expect_eq(list(data.keys()), M.MCP_CONFIG_JSON_FIELDS, f"{label} 字段/顺序")
    return data


def parse_mcp_client_output(ctx: DeployCtx, label: str, proc: subprocess.CompletedProcess) -> dict:
    expect_eq(proc.returncode, 0, f"{label} 退出码")
    expect_eq((proc.stderr or "").strip(), "", f"{label} stderr 应为空（stdout 仅 JSON）")
    data = parse_json_stdout(proc, label)
    expect_eq(list(data.keys()), M.MCP_CLIENT_TOP_LEVEL_FIELDS, f"{label} 顶层字段/顺序（仅 mcpServers）")
    return data


def assert_status_json(ctx: DeployCtx, label: str, *, install_dir: Path, kind: str = "standalone",
                       process_state: str, online, overrides: dict[str, str] | None = None,
                       prefix: list[str] | None = None,
                       expect_exit: int = 0) -> tuple[subprocess.CompletedProcess, dict]:
    proc = connector_cli(ctx, label, [*(prefix or []), "status", "--json"], overrides=overrides)
    expect_eq(proc.returncode, expect_exit, f"{label} 退出码")
    expect_eq((proc.stderr or "").strip(), "", f"{label} stderr 应为空（stdout 仅 JSON）")
    data = parse_json_stdout(proc, label)
    expect_eq(list(data.keys()), STATUS_JSON_FIELDS, f"{label} 固定字段/顺序")
    expect_eq(data.get("install_kind"), kind, f"{label} install_kind")
    expect_eq(data.get("install_dir"), str(install_dir), f"{label} install_dir")
    expect_eq(data.get("config_path"), str(install_dir / "data" / "connector.json"), f"{label} config_path")
    expect_eq(data.get("pat_file"), str(install_dir / "data" / "secrets" / "pat.txt"), f"{label} pat_file")
    expect_eq(data.get("control_entry"), str(install_dir / "connector.sh"), f"{label} control_entry")
    expect_eq(data.get("center_url"), ctx.web_origin, f"{label} center_url")
    expect_eq(data.get("process_state"), process_state, f"{label} process_state")
    if online == "any":
        expect(data.get("online") in (True, False, "unknown"), f"{label} online 三态取值非法")
    elif online == "bool":
        expect(isinstance(data.get("online"), bool), f"{label} online 应为布尔")
    else:
        expect_eq(data.get("online"), online, f"{label} online")
    ctx.scan_text_secrets(label, (proc.stdout or "") + (proc.stderr or ""))
    return proc, data


def assert_info_json(ctx: DeployCtx, label: str, *, install_dir: Path, kind: str = "standalone",
                     version: str = "", overrides: dict[str, str] | None = None,
                     prefix: list[str] | None = None,
                     expect_exit: int = 0,
                     mcp_port: int | None = None) -> tuple[subprocess.CompletedProcess, dict]:
    proc = connector_cli(ctx, label, [*(prefix or []), "info", "--json"], overrides=overrides)
    expect_eq(proc.returncode, expect_exit, f"{label} 退出码")
    expect_eq((proc.stderr or "").strip(), "", f"{label} stderr 应为空（stdout 仅 JSON）")
    data = parse_json_stdout(proc, label)
    expect_eq(list(data.keys()), INFO_JSON_FIELDS, f"{label} 固定字段/顺序")
    expect_eq(data.get("install_format"), 1, f"{label} install_format")
    expect_eq(data.get("install_kind"), kind, f"{label} install_kind")
    expect_eq(data.get("install_dir"), str(install_dir), f"{label} install_dir")
    expect_eq(data.get("config_path"), str(install_dir / "data" / "connector.json"), f"{label} config_path")
    expect_eq(data.get("pat_file"), str(install_dir / "data" / "secrets" / "pat.txt"), f"{label} pat_file")
    expect_eq(data.get("control_entry"), str(install_dir / "connector.sh"), f"{label} control_entry")
    expect_eq(data.get("center_url"), ctx.web_origin, f"{label} center_url")
    if version:
        expect_eq(data.get("source_version"), version, f"{label} source_version")
    want_mcp_port = ctx.connector_mcp_port if mcp_port is None else mcp_port
    expect_eq(data.get("mcp_url"), f"http://127.0.0.1:{want_mcp_port}/mcp", f"{label} mcp_url")
    ctx.scan_text_secrets(label, (proc.stdout or "") + (proc.stderr or ""))
    return proc, data


def wait_connector_state(ctx: DeployCtx, *, install_dir: Path, want_state: str, want_online,
                         timeout: float = 45, overrides: dict[str, str] | None = None) -> dict:
    """轮询指定安装目录的 status --json，直到进程/在线状态满足期望（不依赖当前指针；不写入扫描目标）。"""
    deadline = time.time() + timeout
    last = "未开始"
    while time.time() < deadline:
        proc = connector_cli(ctx, "connector:status-poll", ["--home", str(install_dir), "status", "--json"],
                             scan=False, overrides=overrides)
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


def connector_detail(ctx: DeployCtx) -> dict | None:
    must(ctx.admin_client is not None, "管理员会话未建立")
    r = ctx.admin_client.call("POST", "/connectors/detail", query={"connector_id": ctx.connector_id})
    if r.status == 200 and isinstance(r.data, dict):
        return r.data
    return None


def path_marker(base: Path, rels: list[str]) -> dict[str, tuple[int, str]]:
    out: dict[str, tuple[int, str]] = {}
    for rel in rels:
        p = base / rel
        out[rel] = (H.mode_of(p), H.sha256_file(p))
    return out


def capture_instance_logs(ctx: DeployCtx, tag: str, inst: Path) -> None:
    existing = {lbl for lbl, _, _ in ctx.captures}
    for filename in ("connector.out.log", "connector.err.log"):
        p = inst / "logs" / filename
        if not p.is_file():
            continue
        lbl = f"connector:{tag}:{filename}"
        if lbl in existing:
            continue
        try:
            os.chmod(p, 0o600)
            ctx.capture(lbl, p.read_text(encoding="utf-8", errors="replace"))
        except OSError:
            pass


def phase_connector(ctx: DeployCtx) -> None:
    ca_path = ctx.ca_path
    ca_fp = ctx.ca_fp_main
    pkg = ctx.connector_pkg_dir
    must(pkg is not None, "连接器包未解压")

    with ctx.suite.case("2.1", "连接器包入口/薄模板与 Windows 产物结构检查（不把 Windows 包当 Linux 包运行；旧独立 MCP 资产已删除）"):
        # 旧独立 MCP 资产/命令/测试必须已删除（仅历史 .scratch / 旧 ADR 可保留）。
        for rel in ("src/mcp", "src/cmd/feedstock-mcp", "scripts/package-mcp.sh", "scripts/e2e-mcp.sh", "tests/mcp"):
            expect(not (ROOT / rel).exists(), f"旧独立 MCP 资产不应存在: {rel}")
        rel_paths = sorted(str(p.relative_to(pkg)) for p in pkg.rglob("*") if p.is_file())
        expect_eq(set(rel_paths), set(H.LINUX_STANDALONE_FILES), "Linux 独立包顶层 8 文件清单")
        expect_eq(len(rel_paths), 8, "Linux 独立包文件数应为 8")
        for old_bin in OLD_CONNECTOR_BINS:
            expect(old_bin not in rel_paths, f"Linux 独立包不应包含旧二进制 {old_bin}")
        for old in ("feedstock-mcp", "mcp-server.js", "dist/", "runtime/", "BUILD-INFO",
                    "connector-control.sh", "connector-cli.sh", "connector-cli-install.sh",
                    "connector-ca-trust.sh", "package.json", "node_modules"):
            expect(not any(old in f for f in rel_paths), f"连接器 Linux 包不应包含旧运行资产 {old}")
        expect(not any(f.endswith((".js", ".mjs", ".cjs", ".ts", ".tsx")) for f in rel_paths),
               "连接器 Linux 包不应包含 JS/TS 文件")
        win_names = set(ctx.windows_info["names"])
        wroot = ctx.windows_info["root"]
        expect_eq(len(H.WINDOWS_PACKAGE_FILES), 19, "Windows 包文件数应为 19")
        expect_eq(win_names, {f"{wroot}/{n}" for n in H.WINDOWS_PACKAGE_FILES}, "Windows 包 19 文件清单")
        expect(not any("feedstock-mcp" in n.lower() for n in win_names), "Windows 包不应包含旧独立 MCP 文件")
        with zipfile.ZipFile(ctx.connector_windows) as zf:
            win_connector_ps1 = zf.read(f"{wroot}/connector.ps1").decode("utf-8-sig", "replace")
            win_cli_ps1 = zf.read(f"{wroot}/feedstock-connector-cli.ps1").decode("utf-8-sig", "replace")
            win_main_ps1 = zf.read(f"{wroot}/feedstock-connector.ps1").decode("utf-8-sig", "replace")
            win_installer = zf.read(f"{wroot}/install-connector-windows.ps1").decode("utf-8-sig", "replace")
            win_uninstaller = zf.read(f"{wroot}/uninstall-connector-windows.ps1").decode("utf-8-sig", "replace")
            win_tray = zf.read(f"{wroot}/feedstock-connector-tray.ps1").decode("utf-8-sig", "replace")
        # Windows 模板为薄转发：控制/CLI/主入口仅定位 Go 二进制并透传参数；业务逻辑在 Go。
        for label, text, tokens in (
            ("connector.ps1", win_connector_ps1,
             ("feedstock-connector-managed: v1", "app\\bin\\feedstock-connector.exe",
              "FEEDSTOCK_CONNECTOR_CONTROL_ENTRY", "uninstall-connector-windows.ps1", "$LASTEXITCODE")),
            ("feedstock-connector-cli.ps1", win_cli_ps1,
             ("feedstock-connector-managed: v1", "feedstock-connector-cli.exe", "$LASTEXITCODE", "uninstall")),
            ("feedstock-connector.ps1", win_main_ps1,
             ("feedstock-connector.exe", "$LASTEXITCODE")),
            ("install-connector-windows.ps1", win_installer,
             ("RELEASE-INFO", "SHA256SUMS", "feedstock-connector.exe", "feedstock-connector-agent.exe",
              "feedstock-connector-cli.exe", "feedstock-connector-tray.ps1", "LegacyAgentNames",
              "TrustSystemCa", "NoTrustSystemCa", "PurgeData")),
            ("uninstall-connector-windows.ps1", win_uninstaller,
             ("PurgeData", "-Yes", "feedstock-connector-cli.exe", "feedstock-connector-agent.exe",
              "LegacyAgentNames", "Test-ManagedAgentTool")),
            ("feedstock-connector-tray.ps1", win_tray,
             ("feedstock-connector", "feedstock-connector-tray")),
        ):
            for token in tokens:
                expect(token in text, f"Windows {label} 缺少 {token!r}")
        for label, text in (
            ("connector.ps1", win_connector_ps1), ("feedstock-connector-cli.ps1", win_cli_ps1),
            ("feedstock-connector.ps1", win_main_ps1), ("feedstock-connector-tray.ps1", win_tray),
            ("install-connector-windows.ps1", win_installer), ("uninstall-connector-windows.ps1", win_uninstaller),
        ):
            for forbidden in ("dist\\", ".cjs", "npm", "package.json", "BUILD-INFO", "node_modules",
                              "runtime\\", "Invoke-Download", "Invoke-McpConfig", "feedstock_download_file",
                              "feedstock-mcp"):
                expect(forbidden not in text, f"Windows {label} 不应包含旧 Node/工具实现 {forbidden!r}")
        # 旧 Node 兼容仅允许出现在进程停止/清理归属匹配中（server.js / node.exe + 本安装配置路径）。
        for label, text in (("connector.ps1", win_connector_ps1), ("feedstock-connector-cli.ps1", win_cli_ps1),
                            ("feedstock-connector.ps1", win_main_ps1)):
            expect("node.exe" not in text and "server.js" not in text,
                   f"Windows {label} 薄入口不应启动 Node 进程")
        ih = ctx.run_connector("connector:installer-help", ["bash", str(pkg / "install-connector.sh"), "--help"], cwd=pkg)
        expect_eq(ih.returncode, 0, "install-connector.sh --help 退出码")
        ihelp = (ih.stdout or "") + (ih.stderr or "")
        for token in ("--install-dir", "--cli-dir", "--force-cli", "--non-interactive", "feedstock-connector", "uninstall",
                      "--reconfigure", "--mcp-port", "--trust-system-ca", "--no-trust-system-ca"):
            expect(token in ihelp, f"install-connector.sh --help 缺少 {token}")
        expect("安装技能" not in ihelp and "技能包" not in ihelp and "SKILL" not in ihelp
               and "skills/" not in ihelp,
               "install-connector.sh --help 不应安装/宣传技能包（仅允许说明清理旧 skills 残留）")
        for token in ("feedstock-connector-agent", "--work-root"):
            expect(token in ihelp, f"install-connector.sh --help 应说明 agent CLI 与 --work-root（缺少 {token!r}）")
        ctx.scan_text_secrets("connector:installer-help", ihelp)
        hp = run_wrapper(ctx, "connector:package-help", ["--help"])
        expect_eq(hp.returncode, 0, "连接器包 --help 退出码")
        for word in ("setup", "serve", "feedstock-connector-agent", "ingest", "download"):
            expect(word in (hp.stdout + hp.stderr), f"连接器包 --help 未列出 {word}")
        for old_word in ("feedstock-connector-ingest", "feedstock-connector-download"):
            expect(old_word not in (hp.stdout + hp.stderr), f"连接器包 --help 不应再出现旧工具 {old_word}")
        vp = run_wrapper(ctx, "connector:package-version", ["--version"])
        expect_eq(vp.returncode, 0, "连接器包 --version 退出码")
        expect_eq((vp.stdout + vp.stderr).strip(), f"feedstock-connector {ctx.connector_release.get('release_version', '')}",
                  "连接器包 --version 应输出发布版本")
        sh = run_wrapper(ctx, "connector:setup-help", ["setup", "--help"],
                         overrides={"FEEDSTOCK_CONNECTOR_BOOTSTRAP": "1"})
        expect_eq(sh.returncode, 0, "连接器 setup --help 退出码")
        for token in ("--non-interactive", "--ca-fingerprint", "--new-password-file", "--pat-file", "--mcp-port",
                      "--install-system-ca", "--no-install-system-ca"):
            expect(token in (sh.stdout + sh.stderr), f"连接器 setup --help 缺少 {token}")
        ctx.capture("connector:package-info", json.dumps({
            "linux_release": ctx.connector_release.get("release_version"),
            "linux_app_version": ctx.connector_release.get("version"),
            "linux_commit": ctx.connector_release.get("commit"),
            "linux_files": sorted(str(p.relative_to(pkg)) for p in pkg.rglob("*") if p.is_file()),
            "windows": {k: v for k, v in ctx.windows_info.items() if k != "names"},
            "windows_manual_acceptance": [
                "Windows 原生安装/升级/托盘启停与 -Start/-AutoStart/-NoAutoStart、-McpPort/MCP_PORT",
                "全局 CLI 目标选择（WindowsApps/用户 PATH）、HKCU Path 更新、-CliDir/-ForceCli 冲突交互",
                "当前实例指针 ACL（icacls）与重解析点校验",
                "卸载确认/-Yes/-PurgeData、PATH/CLI/指针/快捷方式/注册表归属清理与自删除",
                "Windows 本地 HTTP /mcp、mcp config、download、ca download/ca trust 与 CurrentUser/LocalMachine 根/certutil（-TrustSystemCa/-NoTrustSystemCa）",
                "PowerShell 5.1 中文输出与系统信任交互",
            ],
        }, ensure_ascii=False, indent=2))
        print(f"  Linux 包: {mask_path(ctx.connector_linux)}（{H.sha256_file(ctx.connector_linux)[:12]}…）", flush=True)
        print(f"  Windows 包: {mask_path(ctx.connector_windows)}（{ctx.windows_info['sha256'][:12]}…，"
              f"{ctx.windows_info['entries']} 条目/仅结构检查；原生行为人工验收）", flush=True)

    with ctx.suite.case("2.2", "错误路径：setup 使用错误 CA 指纹时拒绝、无副作用、诊断脱敏"):
        neg_dir = ctx.work / "connector-neg"
        wrong_fp = "0" * 64
        if wrong_fp == ca_fp:
            wrong_fp = "1" * 64
        proc = run_wrapper(
            ctx,
            "connector:setup-wrong-fingerprint",
            [
                "setup", "--non-interactive", "--no-install-system-ca",
                "--install-dir", str(neg_dir),
                "--center-url", ctx.web_origin,
                "--ca-fingerprint", wrong_fp,
                "--username", "alice",
                "--password-file", str(ctx.secrets_dir / "alice-initial-password"),
                "--new-password-file", str(ctx.secrets_dir / "alice-new-password"),
                "--listen-host", "127.0.0.1", "--listen-port", str(ctx.connector_port),
                "--public-fetch-origin", f"https://127.0.0.1:{ctx.connector_port}",
            ],
            timeout=120,
            overrides={"FEEDSTOCK_CONNECTOR_BOOTSTRAP": "1"},
        )
        out = (proc.stdout or "") + "\n" + (proc.stderr or "")
        expect(proc.returncode != 0, f"CA 指纹不符时 setup 应非零退出，实际 rc={proc.returncode}")
        expect("指纹" in out or "fingerprint" in out.lower(), "CA 指纹不符诊断应说明指纹问题")
        expect("不匹配" in out or "不一致" in out or "mismatch" in out.lower(), "CA 指纹不符诊断应说明不匹配")
        expect(not (neg_dir / "connector.json").exists(), "CA 指纹失败后不应写入 connector.json")
        expect(not (neg_dir / "secrets" / "pat.txt").exists(), "CA 指纹失败后不应写入 PAT 文件")
        hits = H.scan_text(out, {"passwords": [ctx.alice_initial_pw, ctx.alice_new_pw, ctx.admin_new_pw]}, H.PATTERNS_DEFAULT)
        expect(not hits, f"setup 失败诊断命中敏感内容: {sorted(hits)}")
        rl = ctx.admin_client.call("POST", "/connectors/list")
        expect_status(rl, 200, label="admin connectors/list")
        expect_eq(rl.data, [], "CA 指纹失败不应在中心创建连接器")

    with ctx.suite.case("2.3", "独立包非交互安装：setup、账户/所有权/证书、布局/install.env/全局 CLI/当前指针/PATH"):
        must(H.port_is_free(ctx.connector_port), "连接器端口在安装前被占用")
        proc = install_connector(
            ctx, "connector:install", ctx.connector_install,
            port=ctx.connector_port, cli_dir=ctx.connector_cli_dir,
            setup_args=setup_args_for_instance(
                ctx,
                password_file=ctx.secrets_dir / "alice-initial-password",
                new_password_file=ctx.secrets_dir / "alice-new-password",
                port=ctx.connector_port,
                pat_name="deploy-e2e-alice",
            ),
            timeout=300,
        )
        if proc.returncode != 0:
            raise FatalError(f"独立包安装失败: {ctx.fail_tail('connector:install', proc, 40)}")
        out = (proc.stdout or "") + "\n" + (proc.stderr or "")
        ctx.scan_text_secrets("connector:install", out)
        expect("Setup 完成" in out, "安装输出未显示 Setup 完成")
        expect("connector.json" in out, "安装输出未给出 connector.json 位置")
        expect("pat.txt" in out, "安装输出未给出 PAT 文件位置")
        expect("系统信任" in out and "跳过" in out, "安装输出应说明系统信任已跳过（--no-trust-system-ca）")
        expect("--no-install-system-ca" in out or "--no-trust-system-ca" in out,
               "安装输出应说明系统信任跳过来源（--no-install-system-ca / --no-trust-system-ca）")
        expect("ca trust" in out, "跳过系统信任时应提示可运行 feedstock-connector ca trust")
        expect(f"http://127.0.0.1:{ctx.connector_mcp_port}/mcp" in out, "安装输出应显示 MCP HTTP 地址")
        expect("feedstock-connector-agent" in out and "--work-root" in out,
               "安装输出下一步应提示 agent CLI（feedstock-connector-agent --work-root）")
        expect("guide" in out and "validate" in out and "ingest" in out and "download" in out,
               "安装输出下一步应列出 agent CLI 的 guide/validate/ingest/download")
        expect("feedstock-connector-ingest" not in out and "feedstock-connector-download" not in out,
               "安装输出不应再提示旧 agent 工具")
        for rel, want_mode in (
            ("app/bin/feedstock-connector", 0o755),
            ("app/bin/feedstock-connector-agent", 0o755),
            ("connector.sh", 0o755),
            ("install.env", 0o644),
        ):
            p = ctx.connector_install / rel
            expect(p.is_file(), f"安装布局缺少 {rel}")
            if want_mode is not None:
                expect_eq(H.mode_of(p), want_mode, f"{rel} 权限")
        expect(os.access(ctx.connector_install / "connector.sh", os.X_OK), "connector.sh 不可执行")
        # 薄控制入口：包内模板副本，仅设置控制模式并 exec app/bin/feedstock-connector。
        expect_eq(H.sha256_file(ctx.connector_install / "connector.sh"),
                  H.sha256_file(pkg / "connector.sh"), "安装目录 connector.sh 应为包内模板副本")
        ctl_text = (ctx.connector_install / "connector.sh").read_text(encoding="utf-8", errors="replace")
        for token in ("FEEDSTOCK_CONNECTOR_CONTROL_ENTRY=1", "app/bin/feedstock-connector", "exec"):
            expect(token in ctl_text, f"connector.sh 薄入口缺少 {token!r}")
        for rel in ("skills", "data/skills", "app/dist", "app/runtime", "app/docs", "app/config.example.json",
                    "app/README.md", "connector-ca-trust.sh", "connector-control.sh", "connector-cli.sh",
                    "connector-cli-install.sh"):
            expect(not (ctx.connector_install / rel).exists(), f"安装目录不应包含旧/非交付文件 {rel}")
        for old_bin in OLD_CONNECTOR_BINS:
            expect(not (ctx.connector_install / "app" / "bin" / old_bin).exists(),
                   f"app/bin 不应安装旧二进制 {old_bin}")
        state = H.load_env_file(ctx.connector_install / "install.env")
        ctx.connector_state = state
        expect_eq(state.get("INSTALL_FORMAT"), "1", "install.env INSTALL_FORMAT")
        expect_eq(state.get("INSTALL_KIND"), "standalone", "install.env INSTALL_KIND")
        expect_eq(state.get("INSTALL_DIR"), str(ctx.connector_install), "install.env INSTALL_DIR")
        expect_eq(state.get("DATA_DIR"), str(ctx.connector_data), "install.env DATA_DIR")
        expect_eq(state.get("CONNECTOR_DATA_DIR"), str(ctx.connector_data), "install.env CONNECTOR_DATA_DIR")
        expect_eq(state.get("CONNECTOR_PORT"), str(ctx.connector_port), "install.env CONNECTOR_PORT")
        expect_eq(state.get("MCP_PORT"), str(ctx.connector_mcp_port), "install.env MCP_PORT 默认应为连接器端口 + 1")
        expect_eq(state.get("CA_TRUST_STATE"), "skipped", "install.env CA_TRUST_STATE（--no-trust-system-ca）")
        store_skip = state.get("CA_TRUST_STORE", "")
        expect(store_skip == "" or store_skip.endswith("feedstock-connector-ca.crt"),
               "跳过时 CA_TRUST_STORE 应为空或锚文件路径（不应记录已安装）")
        expect_eq(state.get("SOURCE_VERSION"), ctx.connector_release.get("release_version", ""), "install.env SOURCE_VERSION")
        expect_eq(state.get("SOURCE_APP_VERSION"), ctx.connector_release.get("version", ""), "install.env SOURCE_APP_VERSION")
        expect_eq(state.get("SOURCE_COMMIT"), ctx.connector_release.get("commit", ""), "install.env SOURCE_COMMIT")
        expect_eq(state.get("APP_DIR"), str(ctx.connector_install / "app"), "install.env APP_DIR")
        expect(bool(state.get("INSTALLED_AT")), "install.env 缺少 INSTALLED_AT")
        expect(bool(state.get("UPDATED_AT")), "install.env 缺少 UPDATED_AT")
        expect_eq(state.get("GLOBAL_CLI_PATH"), str(ctx.cli_path), "install.env GLOBAL_CLI_PATH")
        expect(ctx.cli_path.is_file(), "未安装全局 CLI")
        expect(os.access(ctx.cli_path, os.X_OK), "全局 CLI 不可执行")
        # 全局 CLI 与 agent CLI 为 Go 二进制（不再安装 shell marker 模板或旧 agent 工具）。
        expect(ctx.cli_path.read_bytes()[:4] == b"\x7fELF", "全局 CLI 应为 Go ELF 二进制")
        agent_path = ctx.connector_cli_dir / "feedstock-connector-agent"
        expect(agent_path.is_file() and os.access(agent_path, os.X_OK),
               "CLI 目录缺少可执行 feedstock-connector-agent")
        expect_eq(H.sha256_file(agent_path), H.sha256_file(pkg / "feedstock-connector-agent"),
                  "CLI 目录 feedstock-connector-agent 应为包内二进制")
        for old_bin in OLD_CONNECTOR_BINS:
            expect(not (ctx.connector_cli_dir / old_bin).exists(), f"CLI 目录不应安装旧 agent 工具 {old_bin}")
            expect(shutil.which(old_bin, path=ctx.connector_env()["PATH"]) is None,
                   f"PATH 不应解析到旧 agent 工具 {old_bin}")
        expect_eq(shutil.which("feedstock-connector-agent", path=ctx.connector_env()["PATH"]), str(agent_path),
                  "PATH 应解析到隔离 agent CLI")
        expect(not (ctx.connector_cli_dir / "feedstock-connector.cmd").exists(),
               "Linux 独立安装不应写出 Windows .cmd 模板")
        expect(ctx.connector_pointer.is_file() and not ctx.connector_pointer.is_symlink(), "当前实例指针未生成")
        expect_eq(H.mode_of(ctx.connector_pointer), 0o600, "当前实例指针文件权限")
        expect_eq(H.mode_of(ctx.connector_pointer.parent), 0o700, "当前实例指针目录权限")
        expect_eq(ctx.connector_pointer.read_text(encoding="utf-8").strip(), str(ctx.connector_install), "当前实例指针内容")
        env = ctx.connector_env()
        expect_eq(shutil.which("feedstock-connector", path=env["PATH"]), str(ctx.cli_path), "PATH 应解析到隔离全局 CLI")
        ctx.capture("connector:pointer", (
            f"path={ctx.connector_pointer}\nmode={oct(H.mode_of(ctx.connector_pointer))}\n"
            f"dir_mode={oct(H.mode_of(ctx.connector_pointer.parent))}\n"
            f"content={ctx.connector_pointer.read_text(encoding='utf-8').strip()}\n"
        ))
        # 全局 CLI 帮助/版本/退出码：任意 cwd 通过 PATH 调用。
        for cli_args in (["--help"], ["-h"], ["help"], ["help", "status"], ["status", "--help"], ["uninstall", "--help"], ["--version"]):
            p = connector_cli(ctx, "connector:cli-" + "-".join(cli_args).replace("--", ""), cli_args)
            expect_eq(p.returncode, 0, f"feedstock-connector {' '.join(cli_args)} 退出码")
        hp = connector_cli(ctx, "connector:cli-help", ["--help"])
        hout = (hp.stdout or "") + (hp.stderr or "")
        for token in ("feedstock-connector", "feedstock-connector-agent", "status", "ingest", "uninstall",
                      "--home", "--json", "示例", "ca download", "ca trust"):
            expect(token in hout, f"全局 CLI 帮助缺少 {token}")
        expect("feedstock-connector-ingest" not in hout and "feedstock-connector-download" not in hout,
               "全局 CLI 帮助不应再出现旧 agent 工具")
        vp = connector_cli(ctx, "connector:cli-version", ["--version"])
        expect_eq(vp.returncode, 0, "全局 CLI --version 退出码")
        vtxt = (vp.stdout or "").strip()
        expect(vtxt.startswith("feedstock-connector "), "全局 CLI --version 输出格式异常")
        expect(ctx.connector_release.get("release_version", "") in vtxt, "全局 CLI --version 未包含发布版本")
        for bad in (["no-such-command"], ["status", "--bad-option"], ["start", "--bad"], ["ingest", "--help"],
                    ["download", "--help"]):
            bp = connector_cli(ctx, "connector:cli-bad-" + "-".join(a.replace("--", "") for a in bad), bad)
            expect_eq(bp.returncode, 2, f"全局 CLI 非法命令/参数应退出 2: {' '.join(bad)}")
            bout = (bp.stdout or "") + (bp.stderr or "")
            expect("下一步" in bout or "feedstock-connector" in bout, "非法命令提示应给出下一步或命令")
            if bad[0] in ("ingest", "download"):
                expect("未知命令" in bout, f"主 CLI 不再提供 {bad[0]} 子命令（应提示未知命令）")
            ctx.scan_text_secrets("connector:cli-bad", bout)
        # setup 产物、权限与秘密边界
        for path, want in (
            (ctx.connector_config, 0o600),
            (ctx.connector_secrets, 0o700),
            (ctx.connector_secrets / "pat.txt", 0o600),
            (ctx.connector_secrets / "ca.crt", 0o600),
            (ctx.connector_secrets / "tls.crt", 0o600),
            (ctx.connector_secrets / "tls.key", 0o600),
            (ctx.connector_storage, 0o700),
        ):
            expect(path.exists(), f"setup 未生成 {mask_path(path)}")
            expect_eq(H.mode_of(path), want, f"{mask_path(path)} 权限")
        cfg_text = ctx.connector_config.read_text(encoding="utf-8")
        cfg = json.loads(cfg_text)
        cid = cfg.get("connector_id") or ""
        cred = cfg.get("credential") or ""
        expect(bool(cid) and re.match(r"^[0-9a-f-]{36}$", cid), "connector.json connector_id 非法")
        expect(cred.startswith("fsc_") and len(cred) >= 20, "connector.json credential 格式异常")
        ctx.connector_id = cid
        ctx.connector_credential = cred
        ctx.add_secret("connector_credentials", cred)
        pat_text = ctx.connector_pat.read_text(encoding="utf-8").strip()
        expect(pat_text.startswith("fspat_") and len(pat_text) >= 20, "secrets/pat.txt PAT 格式异常")
        expect("\n" not in pat_text and " " not in pat_text, "PAT 文件应为单行单 token")
        ctx.alice_pat = pat_text
        ctx.add_secret("pats", pat_text)
        expect_eq(cfg.get("center_url"), ctx.web_origin, "connector.json center_url")
        expect_eq(cfg.get("ca_cert_file"), str(ctx.connector_ca), "connector.json ca_cert_file")
        expect_eq(cfg.get("listen_host"), "127.0.0.1", "connector.json listen_host")
        expect_eq(cfg.get("listen_port"), ctx.connector_port, "connector.json listen_port")
        expect_eq(cfg.get("mcp_listen_port"), ctx.connector_mcp_port,
                  "connector.json mcp_listen_port 默认应为 listen_port + 1")
        expect_eq(cfg.get("public_fetch_origin"), f"https://127.0.0.1:{ctx.connector_port}",
                  "connector.json public_fetch_origin")
        expect_eq(cfg.get("external_ip"), "127.0.0.1", "connector.json external_ip")
        expect_eq(cfg.get("local_api_url"), f"https://127.0.0.1:{ctx.connector_port}", "connector.json local_api_url")
        expect_eq(cfg.get("storage_dir"), str(ctx.connector_storage), "connector.json storage_dir")
        allowed_origins = cfg.get("allowed_origins") or []
        for origin in (
            ctx.web_origin,
            f"https://localhost:{ctx.center_port}",
            f"https://127.0.0.1:{ctx.center_port}",
            f"https://center.feedstock.internal:{ctx.center_port}",
        ):
            expect(origin in allowed_origins, f"connector.json allowed_origins 缺少 {origin}: {allowed_origins}")
        expect_eq(cfg.get("heartbeat_interval_ms"), int(CONNECTOR_HEARTBEAT_MS), "connector.json heartbeat_interval_ms")
        expect(ctx.alice_initial_pw not in cfg_text and ctx.alice_new_pw not in cfg_text, "connector.json 不得包含密码")
        expect("fspat_" not in cfg_text, "connector.json 不得包含 PAT")
        expect("PRIVATE KEY" not in cfg_text, "connector.json 不得包含私钥")
        expect(ctx.raw_marker not in cfg_text, "connector.json 不得包含原文标记")
        # CA / TLS 证书校验
        expect_eq(H.cert_fingerprint(ctx.connector_ca), ca_fp, "setup 保存的 CA 指纹应与中心一致")
        expect(H.cert_valid_now(ctx.connector_secrets / "tls.crt"), "连接器 TLS 证书不在有效期内")
        expect(H.key_matches_cert(ctx.connector_secrets / "tls.crt", ctx.connector_secrets / "tls.key"),
               "连接器 TLS 证书与私钥不匹配")
        expect(not H.cert_is_ca(ctx.connector_secrets / "tls.crt"), "连接器 TLS 证书不应为 CA 证书")
        expect(H.cert_has_eku(ctx.connector_secrets / "tls.crt", "serverAuth"), "连接器 TLS 证书缺少 serverAuth EKU")
        ok, vout = H.verify_cert_chain(ctx.connector_ca, ctx.connector_secrets / "tls.crt", hostname="localhost", ip="127.0.0.1")
        expect(ok, f"连接器 TLS 证书链校验失败: {vout[:200]}")
        dns, ips = H.cert_san(ctx.connector_secrets / "tls.crt")
        expect("localhost" in dns, f"连接器证书 SAN 缺少 localhost: {sorted(dns)}")
        expect("127.0.0.1" in ips, f"连接器证书 SAN 缺少 127.0.0.1: {sorted(ips)}")
        expected_connector_domain = hashlib.sha256(cid.encode("utf-8")).hexdigest()[:8] + ".feedstock-connector.internal"
        expect(expected_connector_domain in dns,
               f"连接器证书 SAN 缺少自动域名 {expected_connector_domain}: {sorted(dns)}")
        expect(ctx.access_host not in dns and ctx.access_host not in ips, "连接器证书 SAN 不应包含中心访问身份")
        # 连接器归属 alice（数据源账户），且签发审计存在
        detail = connector_detail(ctx)
        expect(detail is not None, "管理员查询连接器详情失败")
        expect_eq((detail.get("owner") or {}).get("user_id"), ctx.alice_user_id, "连接器 owner 应为 alice")
        expect_eq(detail.get("connector_id"), cid, "连接器详情 connector_id")
        rq = ctx.admin_client.call(
            "POST", "/audit/query",
            query={"action": "connector.certificate_issue", "decision": "allow", "resource_type": "connector",
                   "resource_id": cid, "page": 1, "page_size": 20},
        )
        expect_status(rq, 200, label="audit query connector.certificate_issue")
        expect((rq.data or {}).get("total", 0) >= 1, "未找到 connector.certificate_issue allow 审计（自动签发未生效）")
        # alice 改密已生效、旧初始密码失效；PAT 可用
        alice_new = Client(ctx.web_origin, ctx.web_origin, ca=str(ca_path), name="alice-new")
        r_login = alice_new.call("POST", "/auth/login", json_body={"username": "alice", "password": ctx.alice_new_pw}, origin=True)
        expect_status(r_login, 200, label="alice 新密码登录")
        expect_eq((r_login.data or {}).get("password_change_required"), False, "alice 改密后 password_change_required")
        expect_eq(((r_login.data or {}).get("user") or {}).get("is_admin"), False, "alice is_admin")
        alice_old = Client(ctx.web_origin, ctx.web_origin, ca=str(ca_path), name="alice-old")
        r_old = alice_old.call("POST", "/auth/login", json_body={"username": "alice", "password": ctx.alice_initial_pw}, origin=True)
        expect_problem(r_old, 401, "auth.invalid_credentials", "alice 旧初始密码登录")
        patc = Client(ctx.web_origin, ctx.web_origin, ca=str(ca_path), name="alice-pat")
        patc.bearer = ctx.alice_pat
        r_me = patc.call("POST", "/auth/me")
        expect_status(r_me, 200, label="alice PAT /auth/me")
        expect_eq((r_me.data or {}).get("username"), "alice", "alice PAT 账户")
        ctx.alice_pat_client = patc

    with ctx.suite.case("2.3b", "agent CLI 命令面：帮助/版本/guide、仅 --work-root 选实例、拒绝旧参数/旧二进制、输出不含自身凭据或旧命令"):
        ap = agent_cli(ctx, "agent:help", ["--help"])
        expect_eq(ap.returncode, 0, "agent --help 退出码")
        ahelp = (ap.stdout or "") + (ap.stderr or "")
        for token in ("guide", "validate", "ingest", "download", "--work-root", "--request", "--project-id",
                      "--file-id", "--out", "--force", "--json", "--version"):
            expect(token in ahelp, f"agent --help 缺少 {token!r}")
        for forbidden in ("--config", "--pat-file", "--home", "ca trust",
                          "feedstock-connector-download", "feedstock-connector-ingest"):
            expect(forbidden not in ahelp, f"agent --help 不应出现 {forbidden!r}")
        av = agent_cli(ctx, "agent:version", ["--version"])
        expect_eq(av.returncode, 0, "agent --version 退出码")
        expect((av.stdout or "").strip().startswith("feedstock-connector-agent "), "agent --version 输出格式异常")
        expect(ctx.connector_release.get("release_version", "") in (av.stdout or ""),
               "agent --version 未包含发布版本")
        gp = agent_cli(ctx, "agent:guide", ["guide"])
        expect_eq(gp.returncode, 0, "agent guide 退出码")
        guide_src = (ROOT / "src" / "internal" / "agentguide" / "guide.md").read_text(encoding="utf-8")
        expect_eq(gp.stdout, guide_src, "agent guide 输出应与唯一指南源逐字节一致")
        expect("feedstock 数据接入" in (gp.stdout or ""), "agent guide 应提示 feedstock 数据接入")
        for cmd, tokens in (
            ("guide", ("--work-root",)),
            ("validate", ("--work-root", "--request", "预检")),
            ("ingest", ("--work-root", "--request", "容器", "接入临时目录")),
            ("download", ("--work-root", "--project-id", "--file-id", "--out", "--force", "--json")),
        ):
            cp = agent_cli(ctx, f"agent:help-{cmd}", [cmd, "--help"])
            expect_eq(cp.returncode, 0, f"agent {cmd} --help 退出码")
            ctext = (cp.stdout or "") + (cp.stderr or "")
            for token in tokens:
                expect(token in ctext, f"agent {cmd} --help 缺少 {token!r}")
            expect("--config" not in ctext and "--home" not in ctext, f"agent {cmd} --help 不应出现旧参数")
        empty_req = ctx.work / "agent-usage-empty.json"
        empty_req.write_text("{}\n", encoding="utf-8")
        os.chmod(empty_req, 0o600)
        no_root = agent_cli(ctx, "agent:ingest-no-root", ["ingest", "--request", str(empty_req)])
        expect_eq(no_root.returncode, 2, "agent ingest 缺 --work-root 退出码")
        expect("--work-root" in ((no_root.stdout or "") + (no_root.stderr or "")),
               "缺 --work-root 诊断应说明 --work-root")
        missing_root = ctx.work / f"no-such-workroot-{ctx.run_id}"
        bad_root = agent_cli(ctx, "agent:ingest-bad-root",
                             ["--work-root", str(missing_root), "ingest", "--request", str(empty_req)],
                             root=missing_root)
        expect_eq(bad_root.returncode, 2, "agent ingest 无效工作根退出码")
        broot_out = (bad_root.stdout or "") + (bad_root.stderr or "")
        expect("当前实例不可用" in broot_out and "运维" in broot_out, "无效工作根应投影为通用实例不可用")
        expect(str(missing_root) not in broot_out, "无效工作根输出不应回显工作根路径")
        old_flag = agent_cli(ctx, "agent:old-flag",
                             ["--work-root", str(ctx.connector_data), "ingest", "--config", "/tmp/ignored",
                              "--request", str(empty_req)])
        expect_eq(old_flag.returncode, 2, "agent 旧 --config 参数应退出 2")
        old_out = (old_flag.stdout or "") + (old_flag.stderr or "")
        expect("--config" not in old_out and "未知参数" in old_out,
               "旧参数被拒时不应回显参数名且应提示未知参数")
        dl_bad = agent_cli(ctx, "agent:download-bad-usage",
                           ["download", "--work-root", str(ctx.connector_data), "--project-id", "not-a-uuid",
                            "--file-id", "not-a-uuid", "--out", str(ctx.work / "never-written")])
        expect_eq(dl_bad.returncode, 2, "agent download 非法 UUID 退出码")
        for old_bin in OLD_CONNECTOR_BINS:
            expect(not (ctx.connector_cli_dir / old_bin).exists(),
                   f"CLI 目录不应存在旧 agent 工具 {old_bin}")

    with ctx.suite.case("2.4", "全局 CLI status/info 固定字段与无秘密；online true/false/unknown；start/stop/restart/logs"):
        wait_connector_state(ctx, install_dir=ctx.connector_install, want_state="running", want_online=True, timeout=45)
        assert_status_json(ctx, "connector:status-running", install_dir=ctx.connector_install,
                           process_state="running", online=True)
        assert_info_json(ctx, "connector:info", install_dir=ctx.connector_install,
                         version=ctx.connector_release.get("release_version", ""))
        hum = connector_cli(ctx, "connector:status-human", ["status"])
        expect_eq(hum.returncode, 0, "status 人类输出退出码")
        htext = (hum.stdout or "") + (hum.stderr or "")
        expect("安装" in htext and str(ctx.connector_install) in htext, "status 人类输出缺少安装信息")
        expect("在线" in htext or "online" in htext, "status 人类输出缺少在线状态")
        ctx.scan_text_secrets("connector:status-human", htext)
        capture_instance_logs(ctx, "a", ctx.connector_install)
        data_rels = [
            "data/connector.json", "data/secrets/pat.txt", "data/secrets/ca.crt",
            "data/secrets/tls.crt", "data/secrets/tls.key",
        ]
        data_before = path_marker(ctx.connector_install, data_rels)
        pid_before = int(ctx.connector_pid_path.read_text(encoding="utf-8").strip())
        # restart：替换后台进程、保留 data/
        rp = connector_cli(ctx, "connector:cli-restart", ["restart"], timeout=120)
        expect_eq(rp.returncode, 0, "全局 CLI restart 退出码")
        wait_connector_state(ctx, install_dir=ctx.connector_install, want_state="running", want_online=True, timeout=45)
        pid_after = int(ctx.connector_pid_path.read_text(encoding="utf-8").strip())
        expect(pid_after != pid_before and pid_after > 1, "restart 应替换后台进程")
        expect_eq(path_marker(ctx.connector_install, data_rels), data_before, "restart 后 data/ 应保留")
        # logs
        lp = connector_cli(ctx, "connector:cli-logs", ["logs", "--lines", "40"])
        expect_eq(lp.returncode, 0, "全局 CLI logs 退出码")
        lout = (lp.stdout or "") + (lp.stderr or "")
        expect(lout.strip() != "", "logs 输出为空")
        expect("connector.err.log" in lout or "connector.out.log" in lout or "heartbeat" in lout or "{" in lout,
               "logs 未显示连接器日志内容")
        ctx.scan_text_secrets("connector:cli-logs", lout)
        # stop：进程 stopped、online 最终 false、data/ 保留
        sp = connector_cli(ctx, "connector:cli-stop", ["stop"], timeout=120)
        expect_eq(sp.returncode, 0, "全局 CLI stop 退出码")
        expect(not ctx.connector_pid_path.exists(), "stop 后 pid 文件应清理")
        wait_connector_state(ctx, install_dir=ctx.connector_install, want_state="stopped", want_online=False, timeout=45)
        assert_status_json(ctx, "connector:status-stopped", install_dir=ctx.connector_install,
                           process_state="stopped", online=False)
        expect_eq(path_marker(ctx.connector_install, data_rels), data_before, "stop 后 data/ 应保留")
        # start：running、online true
        ap = connector_cli(ctx, "connector:cli-start", ["start"], timeout=120)
        expect_eq(ap.returncode, 0, "全局 CLI start 退出码")
        wait_connector_state(ctx, install_dir=ctx.connector_install, want_state="running", want_online=True, timeout=45)
        assert_status_json(ctx, "connector:status-restarted", install_dir=ctx.connector_install,
                           process_state="running", online=True)
        expect_eq(path_marker(ctx.connector_install, data_rels), data_before, "start 后 data/ 应保留")
        # online unknown：临时移走 PAT 文件（只读探测失败 → unknown），随后恢复原文件
        pat_bytes = ctx.connector_pat.read_bytes()
        pat_mode = H.mode_of(ctx.connector_pat)
        hidden = ctx.connector_secrets / "pat.txt.hidden"
        os.replace(ctx.connector_pat, hidden)
        try:
            assert_status_json(ctx, "connector:status-unknown", install_dir=ctx.connector_install,
                               process_state="running", online="unknown")
        finally:
            os.replace(hidden, ctx.connector_pat)
            os.chmod(ctx.connector_pat, pat_mode)
        expect_eq(ctx.connector_pat.read_bytes(), pat_bytes, "PAT 文件恢复后内容应一致")

    with ctx.suite.case("2.4b", "MCP 端口被占用：启动失败并明确报错（不降级/不自动换端口）、HTTPS 不残留监听；释放后恢复"):
        sp = connector_cli(ctx, "connector:conflict-stop", ["stop"], timeout=120)
        expect_eq(sp.returncode, 0, "端口冲突测试前 stop 退出码")
        wait_connector_state(ctx, install_dir=ctx.connector_install, want_state="stopped", want_online=False, timeout=45)
        busy = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        busy.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        busy.bind(("127.0.0.1", ctx.connector_mcp_port))
        busy.listen(1)
        try:
            ap = connector_cli(ctx, "connector:conflict-start", ["start"], timeout=120)
            expect(ap.returncode != 0, f"MCP 端口被占用时 start 应失败，实际 rc={ap.returncode}")
            aout = (ap.stdout or "") + "\n" + (ap.stderr or "")
            ctx.scan_text_secrets("connector:conflict-start", aout)
            for token in ("local MCP HTTP", f"127.0.0.1:{ctx.connector_mcp_port}", "no automatic fallback"):
                expect(token in aout, f"MCP 端口冲突启动失败诊断缺少 {token!r}")
            expect("EADDRINUSE" in aout or "address already in use" in aout.lower(),
                   "MCP 端口冲突启动失败诊断应包含端口占用原因")
            expect(not ctx.connector_pid_path.exists(), "MCP 端口冲突启动失败后不应保留 pid 文件")
            expect(H.port_is_free(ctx.connector_port), "MCP 端口冲突启动失败后 HTTPS 端口不应残留监听")
            expect(not H.port_is_free(ctx.connector_mcp_port), "测试夹具应仍占用 MCP 端口")
        finally:
            busy.close()
        ap2 = connector_cli(ctx, "connector:conflict-restart", ["start"], timeout=120)
        expect_eq(ap2.returncode, 0, "释放 MCP 端口后 start 退出码")
        wait_connector_state(ctx, install_dir=ctx.connector_install, want_state="running", want_online=True, timeout=45)
        probe_after = connector_mcp_probe(ctx, which="a")
        M.expect_mcp_initialize(probe_after, ctx.mcp_spec, label="端口冲突恢复后", req_id=27)
        ctx.mcp_report["port_conflict_start_failure"] = {
            "failed_cleanly": True, "https_listener_closed": True, "recovered": True,
        }

    with ctx.suite.case("2.5", "agent CLI --work-root validate/ingest（宿主绝对 local_disk_path）：created；不建 .ingest-tmp；检索、详情、ticket 与直连下载"):
        fixture_dir = ctx.work / "fixtures" / "ingest"
        fixture_dir.mkdir(parents=True, exist_ok=True)
        fixture_text = (
            "# 部署验证说明\n\n"
            "本文件仅用于 Linux 自动化部署验证的项目接入与取数闭环，不包含真实业务数据。\n\n"
            f"唯一原文标记: {ctx.raw_marker}\n"
        )
        fixture_path = fixture_dir / "l1-deploy-note.md"
        ctx.fixture_bytes = fixture_text.encode("utf-8")
        fixture_path.write_bytes(ctx.fixture_bytes)
        ctx.file_hash = H.sha256_bytes(ctx.fixture_bytes)
        ctx.add_secret("raw_markers", fixture_text.strip())
        request = {
            "schema_version": "1",
            "project": {
                "name": ctx.project_name,
                "summary": "部署验证 L1 夹具项目：用于验证中心安装器、连接器安装、接入、检索与取数闭环。",
                "tags": ["部署验证", "夹具", ctx.mcp_tag_token],
            },
            "files": [
                {
                    "path": ctx.file_path,
                    "local_disk_path": str(fixture_path),
                    "summary": "部署验证说明与接入检查清单（L1 测试夹具）",
                    "content_hash": ctx.file_hash,
                    "classification": "L1",
                }
            ],
        }
        req_path = ctx.work / "fixtures" / "ingest-request.json"
        req_path.write_text(json.dumps(request, ensure_ascii=False, indent=2), encoding="utf-8")
        os.chmod(req_path, 0o600)
        request_bytes_before = req_path.read_bytes()
        # validate：不传工作根与传工作根均可离线通过（独立包按宿主路径核对 hash）；不创建 .ingest-tmp。
        for tag, extra in (("no-root", []), ("with-root", ["--work-root", str(ctx.connector_data)])):
            vp = agent_cli(ctx, f"agent:validate-{tag}", ["validate", "--request", str(req_path), *extra])
            expect_eq(vp.returncode, 0, f"agent validate（{tag}）退出码")
            vout = (vp.stdout or "") + (vp.stderr or "")
            expect("[OK]" in vout and "content_hash" in vout, f"agent validate（{tag}）应输出 [OK] 与 hash 核对")
        expect(not (ctx.connector_data / ".ingest-tmp").exists(), "独立包 validate 不应创建 .ingest-tmp")
        proc = agent_cli(ctx, "agent:ingest", ["--work-root", str(ctx.connector_data), "ingest", "--request", str(req_path)],
                         timeout=180)
        out = (proc.stdout or "") + "\n" + (proc.stderr or "")
        expect_eq(proc.returncode, 0, f"agent ingest 退出码（{out[:160]}）")
        expect_eq(req_path.read_bytes(), request_bytes_before, "ingest 不应修改用户原始请求文件")
        expect(not (ctx.connector_data / ".ingest-tmp").exists(),
               "独立包 ingest 不应创建 .ingest-tmp（仅容器形态复制宿主源文件）")
        result = parse_json_object(proc.stdout) or parse_json_object(out)
        expect(result is not None, "ingest 输出不是 JSON 对象")
        expect_eq(result.get("status"), "created", "ingest status")
        ctx.project_id = result.get("project_id") or ""
        expect(bool(ctx.project_id), "ingest 结果缺少 project_id")
        expect(H.HEX64_RE.match(result.get("snapshot_hash") or "") is not None, "ingest 结果 snapshot_hash 非法")
        # 中心检索（alice PAT）：命中项目、owner=alice、L1、online
        sr = ctx.alice_pat_client.call("POST", "/search", query={"q": ctx.project_name, "search_mode": "keyword"})
        expect_status(sr, 200, label="alice keyword 检索")
        items = (sr.data or {}).get("items") or []
        card = next((it for it in items if it.get("project_id") == ctx.project_id), None)
        expect(card is not None, f"关键词检索未命中刚接入的项目（total={(sr.data or {}).get('total')}）")
        expect_eq(card.get("project_name"), ctx.project_name, "检索卡片 project_name")
        expect_eq(card.get("connector_online"), True, "检索卡片 connector_online")
        expect_eq(card.get("project_max_classification"), "L1", "检索卡片 project_max_classification")
        expect_eq((card.get("owner") or {}).get("user_id"), ctx.alice_user_id, "检索卡片 owner 应为 alice")
        expect_eq(card.get("access_summary"), "direct", "owner 对 L1 项目 access_summary")
        # 项目详情
        dr = ctx.alice_pat_client.call("POST", "/projects/detail", query={"project_id": ctx.project_id})
        expect_status(dr, 200, label="alice 项目详情")
        d = dr.data or {}
        expect_eq(d.get("project_name"), ctx.project_name, "项目详情 project_name")
        expect_eq(d.get("project_max_classification"), "L1", "项目详情 project_max_classification")
        expect_eq((d.get("owner") or {}).get("user_id"), ctx.alice_user_id, "项目详情 owner")
        expect_eq(d.get("connector_online"), True, "项目详情 connector_online")
        expect_eq(d.get("connector_id"), ctx.connector_id, "项目详情 connector_id")
        files = {f.get("path"): f for f in (d.get("files") or [])}
        expect(ctx.file_path in files, f"项目详情缺少文件 {ctx.file_path}")
        fobj = files[ctx.file_path]
        expect_eq(fobj.get("content_hash"), ctx.file_hash, "文件 content_hash")
        expect_eq(fobj.get("classification"), "L1", "文件 classification")
        expect_eq(fobj.get("access_status"), "owner", "文件 access_status（owner）")
        ctx.file_id = fobj.get("file_id") or ""
        expect(bool(ctx.file_id), "文件 file_id 为空")

    with ctx.suite.case("2.6", "请求 fetch-ticket 并直连连接器下载：字节、SHA-256 与响应头一致"):
        tr = ctx.alice_pat_client.call("POST", "/files/fetch-ticket", query={"file_id": ctx.file_id})
        expect_status(tr, 200, label="alice L1 fetch-ticket")
        tk = tr.data or {}
        for f in ("schema_version", "ticket", "connector_url", "expires_at", "file_id", "file_hash"):
            expect_field(tk, f, "ticket")
        ctx.ticket = tk.get("ticket") or ""
        expect(ctx.ticket.startswith("fst_") and len(ctx.ticket) >= 32, "ticket 格式异常")
        ctx.add_secret("tickets", ctx.ticket)
        expect_eq(tk.get("file_id"), ctx.file_id, "ticket file_id")
        expect_eq(tk.get("file_hash"), ctx.file_hash, "ticket file_hash")
        expect(str(tk.get("connector_url", "")).startswith("https://"), "ticket connector_url 必须为 https")
        connector_url = str(tk["connector_url"]).rstrip("/")
        if "/v1/files/content" in connector_url:
            dl_url = f"{connector_url}?file_id={ctx.file_id}"
        else:
            dl_url = f"{connector_url}/v1/files/content?file_id={ctx.file_id}"
        r = http_request(
            dl_url, "POST",
            headers={"Authorization": "Bearer " + ctx.ticket, "Origin": ctx.web_origin},
            body=b"",
            ca=str(ctx.connector_ca),
            timeout=60,
        )
        expect_status(r, 200, label="连接器下载")
        expect_eq(H.sha256_bytes(r.raw), ctx.file_hash, "下载字节 SHA-256")
        expect_eq(r.raw, ctx.fixture_bytes, "下载字节应与夹具原文一致")
        hdr = {k.lower(): v for k, v in r.headers.items()}
        expect_eq(hdr.get("x-feedstock-content-hash"), ctx.file_hash, "下载 X-Feedstock-Content-Hash")
        expect_eq(hdr.get("content-type"), "application/octet-stream", "下载 Content-Type")
        expect_eq(hdr.get("content-length"), str(len(ctx.fixture_bytes)), "下载 Content-Length")
        expect((hdr.get("content-disposition") or "").startswith("attachment"), "下载 Content-Disposition 应 attachment")
        expect("filename*" in (hdr.get("content-disposition") or "").lower(), "下载 Content-Disposition 应含 filename*")
        expect_eq(hdr.get("access-control-allow-origin"), ctx.web_origin, "下载 CORS ACAO")

    with ctx.suite.case("2.7", "本地 MCP 端点（HTTP 回环）：initialize/tools/list 与 spec 一致、Host 白名单、认证/Origin/方法/媒体类型/协议版本拒绝、旧 HTTPS /mcp 404、MCP 端口不提供其他接口、仅回环监听"):
        probe_a = connector_mcp_probe(ctx, which="a")
        mcp_summary = M.expect_mcp_endpoint_contract(
            probe_a, ctx.mcp_spec, label="A",
            expected_version=ctx.connector_release.get("version", ""),
            forbidden=[ctx.alice_pat, ctx.connector_credential, ctx.ticket],
        )
        # Host 白名单（合法/缺失/其他/重复）、MCP 端口仅 POST /mcp、旧 HTTPS /mcp 已移除、仅回环监听。
        M.expect_mcp_host_allowlist(ctx.connector_mcp_port, ctx.alice_pat, ctx.mcp_spec, label="A")
        M.expect_mcp_local_surface(ctx.connector_mcp_port, ctx.alice_pat, ctx.mcp_spec, label="A")
        M.expect_mcp_https_endpoint_gone(
            ctx.connector_port, ctx.connector_ca, ctx.alice_pat, ctx.mcp_spec, label="A"
        )
        lan_ip = M.lan_ipv4()
        M.expect_mcp_loopback_only(ctx.connector_mcp_port, lan_ip, label="A")
        http_probe = M.McpProbe(f"http://127.0.0.1:{ctx.connector_mcp_port}/mcp", ctx.alice_pat, None, label="A-http")
        r_http = http_probe.request(payload={"jsonrpc": "2.0", "id": 19, "method": "ping"})
        M.expect_mcp_jsonrpc(r_http, label="A HTTP ping", expect_id=19)
        # 客户端无需 CA：使用 --client 输出直接调用（在 2.13 详细断言）；此处确认 http:// URL 无 TLS。
        expect(probe_a.url.startswith("http://127.0.0.1:"), "MCP 客户端 URL 应为 HTTP 回环")

        # 本地只读工具：guide 原始 Markdown（无 structuredContent）；root 最小 JSON = 独立包宿主数据目录
        # （`<install>/data`，非 `/data`）；两者不调用中心（审计总数不变）。
        def audit_total_deploy() -> int:
            rq = ctx.admin_client.call("POST", "/audit/query", query={"page": 1, "page_size": 1})
            expect_status(rq, 200, label="audit total")
            return int((rq.data or {}).get("total", 0))

        guide_src = (ROOT / "src" / "internal" / "agentguide" / "guide.md").read_text(encoding="utf-8")
        audit_before_local = audit_total_deploy()
        guide_res = probe_a.call_tool("feedstock_get_ingest_guide", {}, req_id=17)
        M.expect_local_guide(
            guide_res, label="A MCP ingest guide", req_id=17, expected_text=guide_src,
            forbidden=[ctx.alice_pat, ctx.connector_credential, ctx.ticket],
        )
        ctx.capture("mcp:tool-ingest-guide", guide_res.text)
        root_res = probe_a.call_tool("feedstock_get_ingest_work_root", {}, req_id=18)
        root_data = M.expect_local_work_root(
            root_res, label="A MCP ingest work_root", req_id=18, expected_root=ctx.connector_data,
            forbidden=[ctx.alice_pat, ctx.connector_credential, ctx.ticket],
        )
        ctx.capture("mcp:tool-ingest-work-root", root_res.text)
        expect_eq(audit_total_deploy(), audit_before_local, "本地 guide/root 工具不应调用中心（审计总数应不变）")
        expect(str(root_data.get("work_root")) != "/data", "独立包工作根不得为容器内 /data")

        ctx.mcp_report = {
            "endpoint": f"http://127.0.0.1:{ctx.connector_mcp_port}/mcp",
            "mcp_port": ctx.connector_mcp_port,
            "https_endpoint": "removed (404 resource.not_found)",
            "server": mcp_summary.get("server"),
            "tools": mcp_summary.get("tools"),
            "download_tool_present": False,
            "instructions_has_download": True,
            "instructions_has_agent_cli": True,
            "instructions_forbids_own_credentials": True,
            "local_tools": {
                "guide_equals_agentguide": True,
                "guide_has_no_structured_content": True,
                "work_root": str(ctx.connector_data),
                "work_root_is_host_data_dir": True,
                "work_root_not_container_data": True,
                "no_center_calls": True,
            },
            "host_allowlist": {
                "allowed": [f"127.0.0.1:{ctx.connector_mcp_port}", f"localhost:{ctx.connector_mcp_port}",
                            f"LOCALHOST:{ctx.connector_mcp_port}", f"[::1]:{ctx.connector_mcp_port}"],
                "rejected": ["missing", "evil.example", "other-port", "no-port", "duplicate"],
            },
            "mcp_port_other_paths_404": ["/health", "/v1/projects/ingest", "/v1/files/content", "/", "/mcp/", "/MCP"],
            "loopback_only": {"ss_listen": f"127.0.0.1:{ctx.connector_mcp_port}",
                              "lan_tcp_connect": "refused" if lan_ip else "not-tested"},
            "auth_rejections": ["missing", "non-bearer", "wrong-pat"],
            "origin_rejected": True,
            "methods_405_allow_post": ["GET", "DELETE", "OPTIONS"],
            "media_type_errors": ["406 mcp.not_acceptable", "415 mcp.unsupported_media_type"],
            "protocol_version_errors": ["400 -32602 (missing/unsupported)"],
            "unknown_download_tool": "200 -32602",
            "invalid_args_before_center": "mcp.invalid_arguments",
            "ca_required": False,
        }
        ctx.capture("mcp:endpoint-summary", json.dumps(ctx.mcp_report, ensure_ascii=False, indent=2))

    with ctx.suite.case("2.8", "MCP 五工具（3 中心真实调用 + 2 本地只读）：搜索/详情/申请错误映射、溯源字段、无下载、日志无 q/purpose/tags/原文/指南/工作根"):
        probe_a = connector_mcp_probe(ctx, which="a")
        # 项目标签 mcp_tag_token 是项目元数据，合法出现在搜索/详情响应中；只在连接器日志里禁止。
        base_forbidden = [
            ctx.alice_pat, ctx.connector_credential, ctx.ticket,
            ctx.mcp_q_token, ctx.mcp_purpose_token, ctx.raw_marker,
        ]
        # q 仅用于日志泄漏探针：结果可为空，但响应不得回显 q；请求 ID 应等于传输头。
        r_q = probe_a.call_tool(
            "feedstock_search_projects", {"q": ctx.mcp_q_token, "search_mode": "keyword", "top_k": 5}, req_id=20
        )
        s_q = M.expect_tool_success(r_q, label="MCP search（q 探针）", req_id=20, forbidden=base_forbidden)
        ctx.capture("mcp:tool-search-q-token", r_q.text)
        expect_eq(s_q.get("schema_version"), "1", "MCP search schema_version")
        expect_eq(s_q.get("request_id"), M.transport_request_id(r_q), "MCP search request_id 与传输 ID")
        expect(isinstance(s_q.get("items"), list), "MCP search items 应为数组")
        expect(isinstance(s_q.get("total"), int), "MCP search total 应为整数")
        # 真实检索：run_id 同时命中项目文件路径；tags 过滤命中项目标签；断言溯源字段。
        r_search = probe_a.call_tool(
            "feedstock_search_projects",
            {"q": ctx.run_id, "search_mode": "keyword", "tags": [ctx.mcp_tag_token], "top_k": 5},
            req_id=21,
        )
        s_search = M.expect_tool_success(r_search, label="MCP search", req_id=21, forbidden=base_forbidden)
        ctx.capture("mcp:tool-search", r_search.text)
        expect_eq(s_search.get("schema_version"), "1", "MCP search schema_version")
        expect_eq(s_search.get("request_id"), M.transport_request_id(r_search), "MCP search request_id 与传输 ID")
        expect_eq(s_search.get("page"), 1, "MCP search page")
        expect_eq(s_search.get("page_size"), 5, "MCP search page_size")
        items = s_search.get("items") or []
        card = next((it for it in items if isinstance(it, dict) and it.get("project_id") == ctx.project_id), None)
        expect(card is not None, f"MCP search 未命中已接入项目（total={s_search.get('total')}）")
        expect_eq(card.get("project_name"), ctx.project_name, "MCP search 卡片 project_name")
        expect_eq(card.get("connector_id"), ctx.connector_id, "MCP search 卡片 connector_id（溯源 source id）")
        expect_eq(card.get("connector_online"), True, "MCP search 卡片 connector_online（freshness）")
        expect_eq(card.get("project_max_classification"), "L1", "MCP search 卡片 project_max_classification（policy）")
        expect_eq((card.get("owner") or {}).get("user_id"), ctx.alice_user_id, "MCP search 卡片 owner")
        expect_eq(card.get("access_summary"), "direct", "MCP search 卡片 access_summary")
        expect(isinstance(card.get("updated_at"), str) and card["updated_at"] != "", "MCP search 卡片 updated_at")
        mfiles = {f.get("path"): f for f in (card.get("matched_files") or []) if isinstance(f, dict)}
        expect(ctx.file_path in mfiles, "MCP search 命中文件缺少夹具路径")
        mf = mfiles[ctx.file_path]
        expect_eq(mf.get("file_id"), ctx.file_id, "MCP search matched_files file_id")
        expect_eq(mf.get("content_hash"), ctx.file_hash, "MCP search matched_files content_hash")
        expect_eq(mf.get("classification"), "L1", "MCP search matched_files classification")
        expect_eq(mf.get("access_status"), "owner", "MCP search matched_files access_status")
        expect(isinstance(mf.get("updated_at"), str) and mf["updated_at"] != "", "MCP search matched_files updated_at")

        # 项目详情：文件级溯源字段。
        r_get = probe_a.call_tool("feedstock_get_project", {"project_id": ctx.project_id}, req_id=22)
        s_get = M.expect_tool_success(r_get, label="MCP get_project", req_id=22, forbidden=base_forbidden)
        ctx.capture("mcp:tool-get-project", r_get.text)
        expect_eq(s_get.get("project_id"), ctx.project_id, "MCP get_project project_id")
        expect_eq(s_get.get("project_name"), ctx.project_name, "MCP get_project project_name")
        expect_eq(s_get.get("connector_id"), ctx.connector_id, "MCP get_project connector_id")
        expect_eq(s_get.get("connector_online"), True, "MCP get_project connector_online")
        expect_eq(s_get.get("project_max_classification"), "L1", "MCP get_project project_max_classification")
        expect_eq((s_get.get("owner") or {}).get("user_id"), ctx.alice_user_id, "MCP get_project owner")
        expect(s_get.get("discoverability") in ("public", "restricted", "hidden"), "MCP get_project discoverability")
        expect(isinstance(s_get.get("updated_at"), str) and s_get["updated_at"] != "", "MCP get_project updated_at")
        expect_eq(s_get.get("request_id"), M.transport_request_id(r_get), "MCP get_project request_id 与传输 ID")
        gfiles = {f.get("path"): f for f in (s_get.get("files") or []) if isinstance(f, dict)}
        expect(ctx.file_path in gfiles, "MCP get_project 缺少夹具文件")
        gf = gfiles[ctx.file_path]
        expect_eq(gf.get("file_id"), ctx.file_id, "MCP get_project file_id")
        expect_eq(gf.get("content_hash"), ctx.file_hash, "MCP get_project content_hash")
        expect_eq(gf.get("classification"), "L1", "MCP get_project classification")
        expect_eq(gf.get("access_status"), "owner", "MCP get_project access_status")
        expect(isinstance(gf.get("updated_at"), str) and gf["updated_at"] != "", "MCP get_project updated_at")

        # 错误映射：不存在项目 → resource.not_found（不回显 ID）；所有者自申 → validation.failed/access.denied；
        # manage_grants 参数 → mcp.invalid_arguments（不访问中心、不回显 purpose）。
        missing_id = str(uuid.uuid4())
        r_missing = probe_a.call_tool("feedstock_get_project", {"project_id": missing_id}, req_id=23)
        e_missing = M.expect_tool_error(
            r_missing, label="MCP get_project 不存在", req_id=23, code="resource.not_found",
            forbidden=[ctx.alice_pat, ctx.connector_credential, missing_id],
        )
        ctx.capture("mcp:tool-error-not-found", r_missing.text)
        expect_eq(e_missing.get("request_id"), M.transport_request_id(r_missing), "MCP 错误 request_id 与传输 ID")
        r_self = probe_a.call_tool(
            "feedstock_request_access",
            {"resource_type": "file", "resource_id": ctx.file_id, "action": "view", "purpose": "所有者自申（应拒绝）"},
            req_id=24,
        )
        e_self = M.expect_tool_error(
            r_self, label="MCP request_access 所有者自申", req_id=24,
            codes=("validation.failed", "access.denied"),
            forbidden=[ctx.alice_pat, ctx.connector_credential, ctx.raw_marker],
        )
        ctx.capture("mcp:tool-error-self-request", r_self.text)
        expect_eq(e_self.get("request_id"), M.transport_request_id(r_self), "MCP 自申错误 request_id 与传输 ID")
        r_bad = probe_a.call_tool(
            "feedstock_request_access",
            {"resource_type": "file", "resource_id": ctx.file_id, "action": "manage_grants", "purpose": ctx.mcp_purpose_token},
            req_id=25,
        )
        e_bad = M.expect_tool_error(
            r_bad, label="MCP request_access manage_grants", req_id=25, code="mcp.invalid_arguments",
            forbidden=[ctx.alice_pat, ctx.connector_credential, ctx.mcp_purpose_token],
        )
        ctx.capture("mcp:tool-error-invalid-args", r_bad.text)
        expect_eq(e_bad.get("request_id"), M.transport_request_id(r_bad), "MCP 参数错误 request_id 与传输 ID")

        # 日志：仅安全元数据；不得出现 PAT/凭据/q/tags/purpose/请求体/原文/查询词 run_id。
        capture_instance_logs(ctx, "a-mcp", ctx.connector_install)
        logs = connector_logs_for_tag(ctx, "a-mcp")
        expect(logs.strip() != "", "未采集到 A 连接器日志")
        for needle in ('"/mcp"', "request completed", "mcp tool call", "feedstock_search_projects",
                       "feedstock_get_project", "feedstock_request_access",
                       "feedstock_get_ingest_guide", "feedstock_get_ingest_work_root"):
            expect(needle in logs, f"A 连接器日志缺少 MCP 安全元数据 {needle!r}")
        for forbidden in (ctx.alice_pat, ctx.connector_credential, ctx.raw_marker, ctx.mcp_q_token,
                          ctx.mcp_tag_token, ctx.mcp_purpose_token, ctx.run_id,
                          str(ctx.connector_data), "本指南由", "feedstock 数据接入指南",
                          "Authorization", "Bearer ", "jsonrpc", "purpose"):
            expect(forbidden not in logs, f"A 连接器日志命中禁止内容（长度 {len(forbidden)} 的探针/字段）")
        ctx.mcp_report.update({
            "search_ok": True,
            "get_project_ok": True,
            "provenance_fields": ["connector_id", "path", "content_hash", "updated_at", "connector_online",
                                  "classification", "access_status", "access_summary"],
            "errors": {"not_found": "resource.not_found", "self_request": e_self.get("code"),
                       "manage_grants": "mcp.invalid_arguments"},
            "logs_no_sensitive": True,
        })

    with ctx.suite.case("2.9", "agent CLI --work-root download 实栈：真实取数/六字段/字节与 SHA-256、--force/已存在/目录/错误文件/未运行、无敏感输出"):
        probe_a = connector_mcp_probe(ctx, which="a")
        dl_dir = ctx.work / "downloads"
        target = dl_dir / "nested" / "deploy-note.md"
        expect(not target.parent.exists(), "下载前父目录不应存在（验证自动创建）")
        base_args = ["download", "--work-root", str(ctx.connector_data), "--project-id", ctx.project_id,
                     "--file-id", ctx.file_id]
        proc = agent_cli(
            ctx, "agent:download-json", [*base_args, "--out", str(target), "--json"], timeout=120
        )
        expect_eq(proc.returncode, 0, "download --json 退出码")
        expect_eq((proc.stderr or "").strip(), "", "download --json stderr 应为空")
        data = parse_json_stdout(proc, "download --json")
        expect_eq(list(data.keys()), DOWNLOAD_JSON_FIELDS, "download --json 字段/顺序")
        expect_eq(data.get("file_id"), ctx.file_id, "download --json file_id")
        expect_eq(data.get("project_id"), ctx.project_id, "download --json project_id")
        expect_eq(data.get("path"), str(target.resolve()), "download --json path 为宿主绝对目标")
        expect_eq(data.get("bytes"), len(ctx.fixture_bytes), "download --json bytes")
        expect_eq(data.get("sha256"), ctx.file_hash, "download --json sha256")
        expect_eq(data.get("content_hash"), ctx.file_hash, "download --json content_hash")
        expect_eq(data.get("sha256"), data.get("content_hash"), "download sha256 与 content_hash 应相等")
        expect_eq(target.read_bytes(), ctx.fixture_bytes, "download 目标内容应与夹具字节一致")
        expect_eq(H.mode_of(target), 0o600, "download 目标文件权限")
        expect(not list(target.parent.glob(".feedstock-download*")), "download 后不应残留临时文件")
        dl_out = (proc.stdout or "") + "\n" + (proc.stderr or "")
        ctx.scan_text_secrets("connector:download-json", dl_out)
        for forbidden in (ctx.alice_pat, ctx.connector_credential, ctx.ticket, "/v1/files/content"):
            expect(forbidden not in dl_out, "download 输出不应包含 PAT/凭据/ticket/connector_url")

        # 已存在且未 --force：失败、保留旧目标、不产生临时文件。
        stale = b"stale-target-should-not-be-overwritten\n"
        target.write_bytes(stale)
        proc = agent_cli(ctx, "agent:download-exists", [*base_args, "--out", str(target)], timeout=120)
        expect_eq(proc.returncode, 1, "download 目标已存在退出码")
        expect_eq((proc.stdout or "").strip(), "", "download 目标已存在时 stdout 应为空")
        eout = (proc.stderr or "")
        expect("目标文件已存在" in eout and "--force" in eout, "download 已存在诊断应说明目标已存在与 --force")
        expect_eq(target.read_bytes(), stale, "download 未 --force 不应覆盖旧目标")
        expect(not list(target.parent.glob(".feedstock-download*")), "download 失败后不应残留临时文件")
        ctx.scan_text_secrets("connector:download-exists", eout)

        # --force 覆盖并恢复正确内容。
        proc = agent_cli(
            ctx, "agent:download-force", [*base_args, "--out", str(target), "--force", "--json"], timeout=120
        )
        expect_eq(proc.returncode, 0, "download --force 退出码")
        fdata = parse_json_stdout(proc, "download --force --json")
        expect_eq(fdata.get("path"), str(target.resolve()), "download --force path")
        expect_eq(fdata.get("sha256"), ctx.file_hash, "download --force sha256")
        expect_eq(target.read_bytes(), ctx.fixture_bytes, "download --force 应恢复正确内容")
        expect_eq(H.mode_of(target), 0o600, "download --force 目标文件权限")
        ctx.scan_text_secrets("connector:download-force", (proc.stdout or "") + (proc.stderr or ""))

        # 人读输出：中文摘要，不含 PAT/凭据/ticket。
        target_h = dl_dir / "human.md"
        proc = agent_cli(ctx, "agent:download-human", [*base_args, "--out", str(target_h)], timeout=120)
        expect_eq(proc.returncode, 0, "download 人读退出码")
        expect_eq((proc.stderr or "").strip(), "", "download 人读 stderr 应为空")
        hout = proc.stdout or ""
        for token in ("已下载文件到", str(target_h.resolve()), "SHA-256", ctx.file_hash, str(len(ctx.fixture_bytes)), "项目 ID", "文件 ID"):
            expect(token in hout, f"download 人读输出缺少 {token!r}")
        expect_eq(target_h.read_bytes(), ctx.fixture_bytes, "download 人读目标内容")
        ctx.scan_text_secrets("connector:download-human", hout)
        for forbidden in (ctx.alice_pat, ctx.connector_credential, ctx.ticket):
            expect(forbidden not in hout, "download 人读输出不应包含 PAT/凭据/ticket")

        # 目标为目录：失败且不破坏目录。
        dtarget = dl_dir / "a-directory"
        dtarget.mkdir(parents=True, exist_ok=True)
        proc = agent_cli(ctx, "agent:download-dir", [*base_args, "--out", str(dtarget)], timeout=120)
        expect_eq(proc.returncode, 1, "download 目标为目录退出码")
        dout = proc.stderr or ""
        expect("目录" in dout, "download 目标为目录诊断应说明目录")
        expect(dtarget.is_dir(), "download 目标为目录失败后不应删除目录")
        expect_eq((dtarget / ".feedstock-download-temp").exists(), False, "download 目标为目录不应写入")
        ctx.scan_text_secrets("connector:download-dir", dout)

        # 错误文件 ID：中心错误映射（不请求 ticket、不写目标、不回显 ID）。
        wrong_fid = str(uuid.uuid4())
        target_w = dl_dir / "wrong.md"
        proc = agent_cli(
            ctx, "agent:download-wrong-file",
            ["download", "--work-root", str(ctx.connector_data), "--project-id", ctx.project_id,
             "--file-id", wrong_fid, "--out", str(target_w), "--json"],
            timeout=120,
        )
        expect_eq(proc.returncode, 1, "download 错误文件退出码")
        wout = (proc.stdout or "") + (proc.stderr or "")
        expect("resource.not_found" in wout, "download 错误文件应透传中心 resource.not_found")
        expect(wrong_fid not in wout, "download 错误输出不应回显 file_id")
        expect(not target_w.exists(), "download 错误文件不应创建目标")
        expect(not list(dl_dir.glob(".feedstock-download*")), "download 错误后不应残留临时文件")
        ctx.scan_text_secrets("connector:download-wrong-file", wout)

        # 连接器未运行：退出 1 并提示交由运维处理（不给出运维命令）；启动后下载可用、MCP/中心检索仍可用。
        sp = connector_cli(ctx, "connector:download-stop", ["stop"], timeout=120)
        expect_eq(sp.returncode, 0, "download 前 stop 退出码")
        wait_connector_state(ctx, install_dir=ctx.connector_install, want_state="stopped", want_online=False, timeout=45)
        target_s = dl_dir / "stopped.md"
        proc = agent_cli(ctx, "agent:download-stopped", [*base_args, "--out", str(target_s), "--json"], timeout=120)
        expect_eq(proc.returncode, 1, "连接器未运行时 download 退出码")
        sout = (proc.stdout or "") + (proc.stderr or "")
        expect(("连接器" in sout and "运维" in sout) or "无法连接中心服务" in sout,
               "连接器未运行诊断应说明原因并交由运维处理")
        expect("feedstock-connector start" not in sout, "连接器未运行诊断不应给出运维命令")
        expect(not target_s.exists(), "连接器未运行时 download 不应创建目标")
        ctx.scan_text_secrets("connector:download-stopped", sout)
        ap = connector_cli(ctx, "connector:download-start", ["start"], timeout=120)
        expect_eq(ap.returncode, 0, "download 后 start 退出码")
        wait_connector_state(ctx, install_dir=ctx.connector_install, want_state="running", want_online=True, timeout=45)
        # 下载后 MCP 与中心检索仍可用。
        r_after = probe_a.call_tool("feedstock_get_project", {"project_id": ctx.project_id}, req_id=26)
        s_after = M.expect_tool_success(
            r_after, label="下载后 MCP get_project", req_id=26,
            forbidden=[ctx.alice_pat, ctx.connector_credential, ctx.raw_marker, ctx.ticket],
        )
        afiles = {f.get("path"): f for f in (s_after.get("files") or []) if isinstance(f, dict)}
        expect(ctx.file_path in afiles and afiles[ctx.file_path].get("content_hash") == ctx.file_hash,
               "下载后 MCP 仍应返回项目文件与 hash")
        ctx.capture("mcp:tool-get-project-after-download", r_after.text)
        sra = ctx.alice_pat_client.call("POST", "/search", query={"q": ctx.run_id, "search_mode": "keyword"})
        expect_status(sra, 200, label="下载后中心检索")
        expect(any(it.get("project_id") == ctx.project_id for it in ((sra.data or {}).get("items") or [])),
               "下载后中心检索仍应命中项目")
        ctx.download_report = {
            "method": "feedstock-connector-agent --work-root download",
            "json_fields": DOWNLOAD_JSON_FIELDS,
            "path_is_host_target": True,
            "bytes": len(ctx.fixture_bytes),
            "sha256": ctx.file_hash,
            "force_overwrite": True,
            "exists_fails_without_force": True,
            "directory_fails": True,
            "wrong_file_maps_not_found": True,
            "stopped_connector_fails_with_start_hint": True,
            "mcp_and_center_search_after_download": True,
        }

    with ctx.suite.case("2.10", "PAT 缺失/轮换：/mcp 503 与 401 即时生效、mcp config 退出 2 并提示 setup、download 退出 2 并交由运维、恢复后正常"):
        probe_a = connector_mcp_probe(ctx, which="a")
        pat_bytes = ctx.connector_pat.read_bytes()
        pat_mode = H.mode_of(ctx.connector_pat)
        hidden = ctx.connector_secrets / "pat.txt.hidden"
        os.replace(ctx.connector_pat, hidden)
        try:
            M.expect_mcp_pat_not_configured(probe_a, ctx.mcp_spec, label="PAT 缺失")
            mc = connector_cli(
                ctx, "connector:mcp-config-no-pat",
                ["--home", str(ctx.connector_install), "mcp", "config", "--json"],
            )
            expect_eq(mc.returncode, 2, "PAT 缺失时 mcp config 退出码")
            expect_eq((mc.stdout or "").strip(), "", "PAT 缺失时 mcp config stdout 应为空")
            mcerr = mc.stderr or ""
            expect("PAT" in mcerr and "setup" in mcerr, "PAT 缺失时 mcp config 应提示 PAT 与 setup")
            expect("fspat_" not in mcerr, "PAT 缺失错误不应包含 PAT 字面量")
            ctx.scan_text_secrets("connector:mcp-config-no-pat", mcerr)
            mc_client = connector_cli(
                ctx, "connector:mcp-config-no-pat-client",
                ["--home", str(ctx.connector_install), "mcp", "config", "--client"],
            )
            expect_eq(mc_client.returncode, 2, "PAT 缺失时 mcp config --client 退出码")
            expect_eq((mc_client.stdout or "").strip(), "", "PAT 缺失时 mcp config --client stdout 应为空")
            mccerr = mc_client.stderr or ""
            expect("PAT" in mccerr and "setup" in mccerr, "PAT 缺失时 mcp config --client 应提示 PAT 与 setup")
            expect("fspat_" not in mccerr, "PAT 缺失 --client 错误不应包含 PAT 字面量")
            ctx.scan_text_secrets("connector:mcp-config-no-pat-client", mccerr)
            # PAT 缺失时 agent CLI ingest 同样在加载工作根阶段退出 2，通用投影且不触达连接器。
            ing_np = agent_cli(
                ctx, "agent:ingest-no-pat",
                ["--work-root", str(ctx.connector_data), "ingest", "--request", str(req_path)],
            )
            expect_eq(ing_np.returncode, 2, "PAT 缺失时 ingest 退出码")
            ing_np_out = (ing_np.stdout or "") + (ing_np.stderr or "")
            expect("当前实例不可用" in ing_np_out and "运维" in ing_np_out,
                   "PAT 缺失时 ingest 应通用投影并交由运维处理")
            expect("PAT" not in ing_np_out and "pat.txt" not in ing_np_out,
                   "PAT 缺失时 ingest 不得泄露 PAT/秘密路径")
            expect_eq((ing_np.stdout or "").strip(), "", "PAT 缺失时 ingest stdout 应为空（无结果 JSON）")
            no_pat_target = ctx.work / "downloads" / "no-pat.md"
            dl = agent_cli(
                ctx, "agent:download-no-pat",
                ["download", "--work-root", str(ctx.connector_data), "--project-id", ctx.project_id,
                 "--file-id", ctx.file_id, "--out", str(no_pat_target), "--json"],
            )
            expect_eq(dl.returncode, 2, "PAT 缺失时 download 退出码")
            expect_eq((dl.stdout or "").strip(), "", "PAT 缺失时 download stdout 应为空")
            dlerr = dl.stderr or ""
            expect("当前实例不可用" in dlerr and "运维" in dlerr, "PAT 缺失时 download 应通用投影并交由运维处理")
            expect("PAT" not in dlerr and "pat.txt" not in dlerr, "PAT 缺失时 download 不得泄露 PAT/秘密路径")
            expect("feedstock-connector setup" not in dlerr, "PAT 缺失时 download 不应给出运维命令")
            expect(not no_pat_target.exists(), "PAT 缺失时 download 不应创建目标")
        finally:
            os.replace(hidden, ctx.connector_pat)
            os.chmod(ctx.connector_pat, pat_mode)
        expect_eq(ctx.connector_pat.read_bytes(), pat_bytes, "PAT 文件恢复后内容应一致")
        # 仅轮换本地 PAT 文件（中心 PAT 不变）：/mcp 立即改用新 PAT，旧 PAT 401；恢复后旧 PAT 可用。
        fake_pat = "fspat_" + secrets.token_hex(16)
        ctx.add_secret("pats", fake_pat)
        ctx.connector_pat.write_text(fake_pat + "\n", encoding="utf-8")
        os.chmod(ctx.connector_pat, 0o600)
        try:
            M.expect_mcp_problem(probe_a.tools_list(), ctx.mcp_spec, "pat_mismatch", label="PAT 轮换后旧 PAT")
            res_new = probe_a.initialize(pat=fake_pat, headers={M.REQUEST_ID_HEADER: "mcp-e2e-rotated"})
            doc_new = M.expect_mcp_jsonrpc(
                res_new, label="PAT 轮换后新 PAT initialize", expect_id=1, request_id="mcp-e2e-rotated"
            )
            expect_eq(((doc_new.get("result") or {}).get("serverInfo") or {}).get("name"), "feedstock_mcp",
                      "轮换后新 PAT 应可 initialize")
        finally:
            ctx.connector_pat.write_bytes(pat_bytes)
            os.chmod(ctx.connector_pat, pat_mode)
        expect_eq(ctx.connector_pat.read_bytes(), pat_bytes, "PAT 轮换恢复后文件内容应一致")
        M.expect_mcp_initialize(probe_a, ctx.mcp_spec, label="PAT 恢复后", req_id=27)
        wait_connector_state(ctx, install_dir=ctx.connector_install, want_state="running", want_online=True, timeout=45)
        ctx.mcp_report.update({"pat_lifecycle": {"missing_503": True, "rotation_immediate": True,
                                                 "config_and_download_exit_2": True}})

    with ctx.suite.case("2.11", "同目录升级：data/ 与连接器身份保留、旧 skills/.download-tmp 与旧 agent 工具残留清理、服务/检索/MCP 仍可用"):
        for rel in ("skills/legacy", "data/skills/legacy", "data/.download-tmp/legacy"):
            d = ctx.connector_install / rel
            d.mkdir(parents=True, exist_ok=True)
            (d / "LEGACY.txt").write_text("legacy artifact\n", encoding="utf-8")
        # 预置可确认归属（--version 前缀匹配）的旧 agent 工具；升级应清理，不保留旧命令入口。
        for old_bin in OLD_CONNECTOR_BINS:
            lp = ctx.connector_cli_dir / old_bin
            lp.write_text(f"#!/bin/sh\necho '{old_bin} 0.1.0-legacy'\n", encoding="utf-8")
            os.chmod(lp, 0o755)
        for helper in ("connector-control.sh", "connector-ca-trust.sh", "connector-cli.sh"):
            hp = ctx.connector_install / helper
            hp.write_text("#!/bin/sh\n# legacy helper\n", encoding="utf-8")
            os.chmod(hp, 0o755)
        upgrade_rels = [
            "data/connector.json", "data/secrets/pat.txt", "data/secrets/ca.crt",
            "data/secrets/tls.crt", "data/secrets/tls.key",
            f"data/storage/blobs/sha256/{ctx.file_hash}",
        ]
        before = path_marker(ctx.connector_install, upgrade_rels)
        installed_at = H.env_get(ctx.connector_install / "install.env", "INSTALLED_AT")
        pid_before = int(ctx.connector_pid_path.read_text(encoding="utf-8").strip())
        # 升级未传 --mcp-port：应保留已保存的默认 MCP 端口；显式 --trust-system-ca 在 fake root /
        # fake sudo / fake UID 下失败，验证警告+手工命令且不误报已安装、继续完成升级。
        untrusted_root = fake_trust_root(ctx, "connector-untrusted", ctx.connector_ca, trusted=False)
        fake_bin = ctx.work / "fake-bin"
        H.make_fake_sudo(fake_bin)
        upgrade_env = trust_env(ctx, untrusted_root, euid="1000", fake_sudo_bin=fake_bin)
        proc = install_connector(ctx, "connector:upgrade", ctx.connector_install,
                                 port=ctx.connector_port, cli_dir=None, setup_args=None, timeout=300,
                                 trust="yes", env_overrides=upgrade_env)
        if proc.returncode != 0:
            raise FatalError(f"独立包升级失败: {ctx.fail_tail('connector:upgrade', proc, 40)}")
        uout = (proc.stdout or "") + "\n" + (proc.stderr or "")
        ctx.scan_text_secrets("connector:upgrade", uout)
        expect("升级" in uout, "升级输出未说明升级结果")
        expect("系统信任: 未安装" in uout, "升级 --trust-system-ca 失败应如实输出未安装")
        expect("系统信任: 已安装" not in uout, "升级 --trust-system-ca 失败不得误报已安装")
        expect("手工命令:" in uout and "sudo install" in uout, "升级信任失败应给出手工命令")
        expect(not (untrusted_root / "usr" / "local" / "share" / "ca-certificates" / "feedstock-connector-ca.crt").exists(),
               "fake root 下不应写入信任锚文件（fake sudo 应失败）")
        expect_eq(path_marker(ctx.connector_install, upgrade_rels), before, "升级后 data/ 与存储应保留")
        expect(not (ctx.connector_install / "skills").exists(), "升级后旧 skills/ 应清理")
        expect(not (ctx.connector_install / "data" / "skills").exists(), "升级后 data/skills 应清理")
        expect(not (ctx.connector_install / "data" / ".download-tmp").exists(),
               "升级后旧 data/.download-tmp 残留应清理（宿主侧 Go 下载不再使用该目录）")
        for old_bin in OLD_CONNECTOR_BINS:
            expect(not (ctx.connector_cli_dir / old_bin).exists(), f"升级后旧 agent 工具残留应清理: {old_bin}")
        for helper in ("connector-control.sh", "connector-ca-trust.sh", "connector-cli.sh"):
            expect(not (ctx.connector_install / helper).exists(), f"升级后旧 helper 残留应清理: {helper}")
        state = H.load_env_file(ctx.connector_install / "install.env")
        expect_eq(state.get("INSTALLED_AT"), installed_at, "升级应保留 INSTALLED_AT")
        expect_eq(state.get("MCP_PORT"), str(ctx.connector_mcp_port), "升级未传 --mcp-port 应保留默认 MCP 端口")
        expect_eq(state.get("CA_TRUST_STATE"), "not_installed", "升级 --trust-system-ca 失败 CA_TRUST_STATE 不应误报")
        expect_eq(state.get("GLOBAL_CLI_PATH"), str(ctx.cli_path), "升级未显式 --cli-dir 时应保留全局 CLI 位置")
        expect(ctx.cli_path.is_file() and os.access(ctx.cli_path, os.X_OK), "升级后全局 CLI 应仍在原位置且可执行")
        expect_eq(ctx.connector_pointer.read_text(encoding="utf-8").strip(), str(ctx.connector_install),
                  "升级后当前指针仍指向本实例")
        wait_connector_state(ctx, install_dir=ctx.connector_install, want_state="running", want_online=True, timeout=45)
        pid_after = int(ctx.connector_pid_path.read_text(encoding="utf-8").strip())
        expect(pid_after != pid_before and pid_after > 1, "升级应重启后台进程")
        cfg = json.loads(ctx.connector_config.read_text(encoding="utf-8"))
        expect_eq(cfg.get("connector_id"), ctx.connector_id, "升级后 connector_id 应保留")
        expect_eq(cfg.get("credential"), ctx.connector_credential, "升级后连接器凭据应保留")
        expect_eq(cfg.get("mcp_listen_port"), ctx.connector_mcp_port, "升级后 connector.json mcp_listen_port 应保留")
        expect_eq(cfg.get("listen_port"), ctx.connector_port, "升级后 listen_port 应保留")
        sr = ctx.alice_pat_client.call("POST", "/search", query={"q": ctx.project_name, "search_mode": "keyword"})
        expect_status(sr, 200, label="升级后检索")
        card = next((it for it in ((sr.data or {}).get("items") or []) if it.get("project_id") == ctx.project_id), None)
        expect(card is not None, "升级后检索丢失已接入项目")
        expect_eq(card.get("connector_online"), True, "升级后检索卡片 connector_online")
        expect_eq(card.get("project_max_classification"), "L1", "升级后项目密级")
        # 升级后 MCP 随新连接器进程恢复：initialize/tools/list/search。
        probe_up = connector_mcp_probe(ctx, which="a")
        M.expect_mcp_initialize(probe_up, ctx.mcp_spec, label="升级后", req_id=30)
        M.expect_mcp_tools_list(probe_up, ctx.mcp_spec, label="升级后", req_id=31)
        r_up = probe_up.call_tool("feedstock_search_projects", {"q": ctx.run_id, "search_mode": "keyword", "top_k": 5}, req_id=32)
        s_up = M.expect_tool_success(
            r_up, label="升级后 MCP search", req_id=32,
            forbidden=[ctx.alice_pat, ctx.connector_credential, ctx.raw_marker, ctx.ticket],
        )
        expect(any(it.get("project_id") == ctx.project_id for it in (s_up.get("items") or [])),
               "升级后 MCP 搜索应仍命中项目")
        expect_eq(s_up.get("request_id"), M.transport_request_id(r_up), "升级后 MCP request_id 与传输 ID")
        ctx.capture("mcp:tool-search-after-upgrade", r_up.text)
        capture_instance_logs(ctx, "a-upgrade", ctx.connector_install)
        ctx.capture("connector:install.env", (ctx.connector_install / "install.env").read_text(encoding="utf-8", errors="replace"))

    with ctx.suite.case("2.12", "第二实例（bob，显式不同 MCP 端口）与实例选择：--home > 环境变量 > 当前指针；bob L2 项目经 MCP 申请为 pending 并留审计/待办"):
        used_ports = {ctx.center_port, ctx.connector_port, ctx.connector_mcp_port}
        b_port = ctx.connector_port + 2
        while b_port in used_ports or not H.port_is_free(b_port):
            b_port += 1
        used_ports.add(b_port)
        used_ports.add(b_port + 1)
        b_mcp_port = b_port + 2
        while b_mcp_port in used_ports or b_mcp_port == ctx.connector_mcp_port or not H.port_is_free(b_mcp_port):
            b_mcp_port += 1
        used_ports.add(b_mcp_port)
        must(b_port != ctx.connector_port and b_mcp_port != ctx.connector_mcp_port, "第二实例端口/ MCP 端口不可用")
        ctx.b_port = b_port
        ctx.b_mcp_port = b_mcp_port
        # 第二实例显式 --mcp-port（与默认 listen_port + 1 不同）覆盖自定义端口；默认自动检查系统信任，
        # 用 fake root 已信任路径验证“已信任不提示且不安装”，不触碰宿主信任。
        trusted_root_b = fake_trust_root(ctx, "connector-b-trusted", ctx.connector_ca, trusted=True)
        proc = install_connector(
            ctx, "connector:install-b", ctx.connector_install_b,
            port=b_port, cli_dir=ctx.connector_cli_dir,
            setup_args=setup_args_for_instance(ctx, pat_file=ctx.bob_pat_file, port=b_port),
            timeout=300, mcp_port=ctx.b_mcp_port, trust="none",
            env_overrides=trust_env(ctx, trusted_root_b),
        )
        if proc.returncode != 0:
            raise FatalError(f"第二实例安装失败: {ctx.fail_tail('connector:install-b', proc, 40)}")
        bout = (proc.stdout or "") + "\n" + (proc.stderr or "")
        ctx.scan_text_secrets("connector:install-b", bout)
        expect("系统信任" in bout and ("已受系统信任" in bout or "已信任" in bout),
               "第二实例（fake root 已信任）安装输出应报告已受系统信任")
        expect("无需安装" in bout, "已受系统信任时不应提示/执行安装")
        expect(f"http://127.0.0.1:{ctx.b_mcp_port}/mcp" in bout, "第二实例安装输出应显示自定义 MCP 地址")
        wait_connector_state(ctx, install_dir=ctx.connector_install_b, want_state="running", want_online=True, timeout=45)
        expect_eq(ctx.connector_pointer.read_text(encoding="utf-8").strip(), str(ctx.connector_install_b),
                  "第二实例安装后当前指针应指向 B")
        assert_status_json(ctx, "connector:status-b", install_dir=ctx.connector_install_b,
                           process_state="running", online=True)
        state_b = H.load_env_file(ctx.connector_install_b / "install.env")
        expect_eq(state_b.get("INSTALL_KIND"), "standalone", "第二实例 INSTALL_KIND")
        expect_eq(state_b.get("GLOBAL_CLI_PATH"), str(ctx.cli_path), "第二实例应复用同一全局 CLI")
        expect_eq(state_b.get("MCP_PORT"), str(ctx.b_mcp_port), "第二实例 install.env 应记录显式 MCP 端口")
        expect_eq(state_b.get("CA_TRUST_STATE"), "trusted", "第二实例（fake root 已信任）CA_TRUST_STATE")
        cfg_b = json.loads((ctx.connector_install_b / "data" / "connector.json").read_text(encoding="utf-8"))
        expect_eq(cfg_b.get("mcp_listen_port"), ctx.b_mcp_port, "第二实例 connector.json mcp_listen_port")
        expect_eq(cfg_b.get("listen_port"), b_port, "第二实例 connector.json listen_port")
        bob_connector_id = cfg_b.get("connector_id") or ""
        expect(bool(bob_connector_id) and bob_connector_id != ctx.connector_id, "第二实例应使用独立连接器")
        expect_eq(ctx.connector_pat_b.read_text(encoding="utf-8").strip(), ctx.bob_pat, "第二实例应使用 bob 的 PAT")
        # 两实例 MCP 端口独立：B 用 bob PAT 在自定义端口可用；旧 HTTPS /mcp 在 B 端口 404；A 仍可用。
        probe_b_http = connector_mcp_probe(ctx, which="b")
        M.expect_mcp_initialize(probe_b_http, ctx.mcp_spec, label="B HTTP", req_id=1)
        M.expect_mcp_https_endpoint_gone(ctx.b_port, ctx.connector_ca_b, ctx.bob_pat, ctx.mcp_spec, label="B")
        M.expect_mcp_initialize(connector_mcp_probe(ctx, which="a"), ctx.mcp_spec, label="A（B 运行中）", req_id=27)
        expect(ctx.b_mcp_port != b_port + 1,
               "第二实例 MCP 端口应为显式自定义端口（与默认 listen_port + 1 不同）")
        ctx.mcp_report["two_instances"] = {
            "a": {"https_port": ctx.connector_port, "mcp_port": ctx.connector_mcp_port, "mcp_host": "127.0.0.1"},
            "b": {"https_port": ctx.b_port, "mcp_port": ctx.b_mcp_port, "mcp_host": "127.0.0.1"},
            "independent": True,
        }
        r_detail_b = ctx.admin_client.call("POST", "/connectors/detail", query={"connector_id": bob_connector_id})
        expect_status(r_detail_b, 200, label="管理员查询 B 连接器详情")
        expect_eq((((r_detail_b.data or {}).get("owner") or {}).get("user_id")), ctx.bob_user_id, "B 连接器 owner 应为 bob")
        capture_instance_logs(ctx, "b", ctx.connector_install_b)

        # bob 的 L2 项目经 B 连接器接入 → alice 通过中心与 MCP 检索/详情/申请 fetch_raw（pending）。
        bob_fixture = ctx.work / "fixtures" / "bob-l2" / f"report-{ctx.run_id}.md"
        bob_fixture.parent.mkdir(parents=True, exist_ok=True)
        bob_marker = f"FEEDSTOCK-DEPLOY-BOB-RAW-{ctx.run_id.upper()}"
        bob_text = f"# bob 的 L2 夹具\n\n唯一原文标记: {bob_marker}\n"
        ctx.bob_fixture_bytes = bob_text.encode("utf-8")
        bob_fixture.write_bytes(ctx.bob_fixture_bytes)
        ctx.bob_file_hash = H.sha256_bytes(ctx.bob_fixture_bytes)
        ctx.add_secret("raw_markers", bob_marker)
        ctx.bob_project_name = f"MCP L2 申请验证项目 {ctx.run_id}"
        bob_file_path = f"bob-l2/report-{ctx.run_id}.md"
        bob_req_path = ctx.work / "fixtures" / "bob-ingest-request.json"
        bob_req_path.write_text(json.dumps({
            "schema_version": "1",
            "project": {
                "name": ctx.bob_project_name,
                "summary": "bob 的 L2 项目：用于验证 alice 经 MCP 申请 L2 原文（pending）。",
                "tags": ["MCP申请", "L2"],
            },
            "files": [{
                "path": bob_file_path,
                "local_disk_path": str(bob_fixture),
                "summary": f"bob L2 原文夹具 {ctx.run_id}",
                "content_hash": ctx.bob_file_hash,
                "classification": "L2",
            }],
        }, ensure_ascii=False, indent=2), encoding="utf-8")
        os.chmod(bob_req_path, 0o600)
        # B 实例（bob 所有）经其工作根提交；A 的当前指针不影响显式 --work-root。
        ins = agent_cli(
            ctx, "agent:bob-ingest",
            ["--work-root", str(ctx.connector_data_b), "ingest", "--request", str(bob_req_path)],
            timeout=180, root=ctx.connector_data_b,
        )
        expect_eq(ins.returncode, 0, f"bob 的 L2 项目 ingest 退出码（{(ins.stderr or '')[:160]}）")
        iout = (ins.stdout or "") + "\n" + (ins.stderr or "")
        ires = parse_json_object(ins.stdout) or parse_json_object(iout)
        expect(ires is not None and ires.get("status") == "created", "bob L2 项目 ingest 应 created")
        ctx.bob_project_id = ires.get("project_id") or ""
        expect(bool(ctx.bob_project_id), "bob L2 项目缺少 project_id")
        # 中心检索（alice PAT）：bob 的 L2 项目可见、owner=bob、requestable、命中文件携带 file_id/hash。
        sr_b = ctx.alice_pat_client.call("POST", "/search", query={"q": ctx.run_id, "search_mode": "keyword"})
        expect_status(sr_b, 200, label="alice 检索 bob L2 项目")
        card_b = next((it for it in ((sr_b.data or {}).get("items") or []) if it.get("project_id") == ctx.bob_project_id), None)
        expect(card_b is not None, "alice 关键词检索未命中 bob 的 L2 项目")
        expect_eq(card_b.get("project_max_classification"), "L2", "bob 项目密级")
        expect_eq((card_b.get("owner") or {}).get("user_id"), ctx.bob_user_id, "bob 项目 owner")
        expect_eq(card_b.get("connector_online"), True, "bob 项目 connector_online")
        expect_eq(card_b.get("access_summary"), "requestable", "bob L2 项目对 alice 的 access_summary")
        bm = {f.get("path"): f for f in (card_b.get("matched_files") or []) if isinstance(f, dict)}
        expect(bob_file_path in bm, "alice 检索 bob L2 项目缺少命中文件")
        expect_eq(bm[bob_file_path].get("access_status"), "requestable", "bob L2 文件对 alice 的 access_status")
        ctx.bob_file_id = bm[bob_file_path].get("file_id") or ""
        expect(bool(ctx.bob_file_id), "bob L2 文件 file_id 为空")

        # MCP（alice PAT，A 连接器）搜索/详情 bob 的 L2 项目，并申请 fetch_raw → pending。
        probe_bob = connector_mcp_probe(ctx, which="a")
        bob_forbidden = [ctx.alice_pat, ctx.connector_credential, ctx.bob_pat, ctx.raw_marker, bob_marker, ctx.mcp_q_token]
        r_bs = probe_bob.call_tool(
            "feedstock_search_projects", {"q": ctx.run_id, "search_mode": "keyword", "top_k": 5}, req_id=40
        )
        s_bs = M.expect_tool_success(r_bs, label="MCP alice 搜索 bob L2", req_id=40, forbidden=bob_forbidden)
        ctx.capture("mcp:tool-search-bob-l2", r_bs.text)
        card_m = next((it for it in (s_bs.get("items") or []) if it.get("project_id") == ctx.bob_project_id), None)
        expect(card_m is not None, "MCP 搜索未返回 bob 的 L2 项目")
        expect_eq((card_m.get("owner") or {}).get("user_id"), ctx.bob_user_id, "MCP 搜索 bob 项目 owner")
        expect_eq(card_m.get("project_max_classification"), "L2", "MCP 搜索 bob 项目密级")
        expect_eq(card_m.get("access_summary"), "requestable", "MCP 搜索 bob 项目 access_summary")
        mfb = {f.get("path"): f for f in (card_m.get("matched_files") or []) if isinstance(f, dict)}
        expect(bob_file_path in mfb, "MCP 搜索 bob 项目缺少命中文件")
        expect_eq(mfb[bob_file_path].get("file_id"), ctx.bob_file_id, "MCP 搜索 bob 文件 file_id")
        expect_eq(mfb[bob_file_path].get("content_hash"), ctx.bob_file_hash, "MCP 搜索 bob 文件 content_hash")
        expect_eq(mfb[bob_file_path].get("classification"), "L2", "MCP 搜索 bob 文件 classification")
        expect_eq(mfb[bob_file_path].get("access_status"), "requestable", "MCP 搜索 bob 文件 access_status")
        r_bg = probe_bob.call_tool("feedstock_get_project", {"project_id": ctx.bob_project_id}, req_id=41)
        s_bg = M.expect_tool_success(r_bg, label="MCP get_project bob L2", req_id=41, forbidden=bob_forbidden)
        ctx.capture("mcp:tool-get-project-bob-l2", r_bg.text)
        expect_eq(s_bg.get("project_id"), ctx.bob_project_id, "MCP bob 项目详情 project_id")
        expect_eq(s_bg.get("connector_id"), bob_connector_id, "MCP bob 项目详情 connector_id")
        expect_eq((s_bg.get("owner") or {}).get("user_id"), ctx.bob_user_id, "MCP bob 项目详情 owner")
        bfiles = {f.get("path"): f for f in (s_bg.get("files") or []) if isinstance(f, dict)}
        expect(bob_file_path in bfiles, "MCP bob 项目详情缺少 L2 文件")
        expect_eq(bfiles[bob_file_path].get("file_id"), ctx.bob_file_id, "MCP bob 详情 file_id")
        expect_eq(bfiles[bob_file_path].get("content_hash"), ctx.bob_file_hash, "MCP bob 详情 content_hash")
        expect_eq(bfiles[bob_file_path].get("access_status"), "requestable", "MCP bob 详情 access_status")
        purpose = f"申请 bob 的 L2 原文用于部署验证（经 MCP）：{ctx.mcp_purpose_token}"
        r_ra = probe_bob.call_tool(
            "feedstock_request_access",
            {"resource_type": "file", "resource_id": ctx.bob_file_id, "action": "fetch_raw", "purpose": purpose},
            req_id=42,
        )
        s_ra = M.expect_tool_success(
            r_ra, label="MCP request_access bob L2", req_id=42,
            forbidden=[ctx.alice_pat, ctx.connector_credential, ctx.bob_pat, ctx.raw_marker, bob_marker],
        )
        ctx.capture("mcp:tool-request-access-bob-l2", r_ra.text)
        grant_id = s_ra.get("grant_id") or ""
        expect(bool(grant_id), "MCP request_access 缺少 grant_id")
        expect_eq(s_ra.get("schema_version"), "1", "MCP request_access schema_version")
        expect_eq(s_ra.get("resources"), [{"type": "file", "id": ctx.bob_file_id}], "MCP request_access resources")
        expect_eq(s_ra.get("subject"), {"type": "user", "id": ctx.alice_user_id}, "MCP request_access subject 固定 alice")
        expect_eq(s_ra.get("action"), "fetch_raw", "MCP request_access action")
        expect_eq(s_ra.get("state"), "pending", "MCP request_access state 应为 pending")
        expect_eq(s_ra.get("purpose"), purpose, "MCP request_access purpose")
        expect(isinstance(s_ra.get("created_at"), str) and s_ra["created_at"] != "", "MCP request_access created_at")
        expect(isinstance(s_ra.get("expires_at"), str) and s_ra["expires_at"] != "", "MCP request_access expires_at")
        expect_eq(s_ra.get("request_id"), M.transport_request_id(r_ra), "MCP request_access request_id 与传输 ID")
        # 审计 grant.request pending 与 alice 待办可见。
        aq = ctx.admin_client.call(
            "POST", "/audit/query",
            query={"action": "grant.request", "resource_id": grant_id, "page": 1, "page_size": 20},
        )
        expect_status(aq, 200, label="audit grant.request")
        aitems = (aq.data or {}).get("items") or []
        expect(len(aitems) >= 1, "未找到 grant.request 审计")
        expect(any(it.get("decision") == "pending" for it in aitems), "grant.request 审计 decision 应为 pending")
        gl = ctx.alice_pat_client.call("POST", "/grants/list", query={"state": "pending"})
        expect_status(gl, 200, label="alice grants/list pending")
        expect(any(g.get("grant_id") == grant_id for g in (gl.data or [])), "alice 待办列表应包含 L2 申请")
        # 日志：MCP 请求不泄露 run_id（q）、purpose、原文、PAT；B 日志不泄露秘密/原文。
        capture_instance_logs(ctx, "a-bob-mcp", ctx.connector_install)
        alogs = connector_logs_for_tag(ctx, "a-bob-mcp")
        expect(alogs.strip() != "", "未采集到 A 连接器日志（bob L2 场景）")
        for forbidden in (ctx.alice_pat, ctx.connector_credential, ctx.bob_pat, ctx.raw_marker, bob_marker,
                          ctx.mcp_purpose_token, ctx.run_id, "Authorization", "Bearer ", "jsonrpc", "purpose"):
            expect(forbidden not in alogs, f"A 连接器日志（bob L2 场景）命中禁止内容（长度 {len(forbidden)} 的探针/字段）")
        capture_instance_logs(ctx, "b-bob", ctx.connector_install_b)
        blogs = connector_logs_for_tag(ctx, "b-bob")
        expect(blogs.strip() != "", "未采集到 B 连接器日志")
        for forbidden in (ctx.alice_pat, ctx.bob_pat, ctx.connector_credential, ctx.raw_marker, bob_marker,
                          "Authorization", "Bearer ", "jsonrpc"):
            expect(forbidden not in blogs, f"B 连接器日志命中禁止内容（长度 {len(forbidden)} 的探针/字段）")
        ctx.mcp_report.update({
            "l2_request_access": {"grant_id": grant_id, "state": "pending", "subject": "current pat user (alice)",
                                  "resource": "bob L2 file", "audit_grant_request": "pending",
                                  "alice_pending_list": True},
        })

        # 实例选择：当前指针 = B；环境变量只临时选择 A，不改指针；--home > 环境变量；use 校验/更新。
        assert_status_json(ctx, "connector:status-env-a", install_dir=ctx.connector_install,
                           process_state="running", online=True,
                           overrides={"FEEDSTOCK_CONNECTOR_HOME": str(ctx.connector_install)})
        expect_eq(ctx.connector_pointer.read_text(encoding="utf-8").strip(), str(ctx.connector_install_b),
                  "环境变量选择实例不应修改当前指针")
        # --home 优先于环境变量：env=A 且 --home B → B
        assert_status_json(ctx, "connector:status-home-b", install_dir=ctx.connector_install_b,
                           process_state="running", online=True,
                           prefix=["--home", str(ctx.connector_install_b)],
                           overrides={"FEEDSTOCK_CONNECTOR_HOME": str(ctx.connector_install)})
        # --home A（指针为 B）→ A，指针不变
        assert_status_json(ctx, "connector:status-home-a", install_dir=ctx.connector_install,
                           process_state="running", online=True,
                           prefix=["--home", str(ctx.connector_install)])
        expect_eq(ctx.connector_pointer.read_text(encoding="utf-8").strip(), str(ctx.connector_install_b),
                  "--home 选择实例不应修改当前指针")
        # use 校验与更新：A → 指针 A；非法目录退出 2 且不改指针；再 use B
        up = connector_cli(ctx, "connector:use-a", ["use", str(ctx.connector_install)])
        expect_eq(up.returncode, 0, "use A 退出码")
        expect_eq(ctx.connector_pointer.read_text(encoding="utf-8").strip(), str(ctx.connector_install),
                  "use A 后指针应指向 A")
        assert_status_json(ctx, "connector:status-after-use-a", install_dir=ctx.connector_install,
                           process_state="running", online=True)
        bad = connector_cli(ctx, "connector:use-invalid", ["use", str(ctx.work / "no-such-install")])
        expect_eq(bad.returncode, 2, "use 非法目录应退出 2")
        expect_eq(ctx.connector_pointer.read_text(encoding="utf-8").strip(), str(ctx.connector_install),
                  "use 失败不应修改当前指针")
        upb = connector_cli(ctx, "connector:use-b", ["use", str(ctx.connector_install_b)])
        expect_eq(upb.returncode, 0, "use B 退出码")
        expect_eq(ctx.connector_pointer.read_text(encoding="utf-8").strip(), str(ctx.connector_install_b),
                  "use B 后指针应指向 B")
        expect_eq(H.mode_of(ctx.connector_pointer), 0o600, "use 后指针文件权限")
        expect_eq(H.mode_of(ctx.connector_pointer.parent), 0o700, "use 后指针目录权限")

    with ctx.suite.case("2.13", "全局 CLI mcp config：--client（HTTP 回环 URL、无 CA/type）可直接粘贴并驱动 /mcp、--json 字段/URL/PAT/CA 保留、--home 多实例、离线、旧配置缺 mcp_listen_port 推导、非法端口、未 setup"):
        a_json_proc = mcp_config_json(ctx, "config:a-json", extra_args=["--home", str(ctx.connector_install)])
        a_data = parse_mcp_config_output(ctx, "config:a-json", a_json_proc)
        M.assert_mcp_config_data(
            a_data, label="config:a-json", mcp_port=ctx.connector_mcp_port, pat=ctx.alice_pat,
            data_dir=ctx.connector_data, ca_file=ctx.connector_ca, install_kind="standalone",
        )
        b_json_proc = mcp_config_json(ctx, "config:b-json", extra_args=["--home", str(ctx.connector_install_b)])
        b_data = parse_mcp_config_output(ctx, "config:b-json", b_json_proc)
        M.assert_mcp_config_data(
            b_data, label="config:b-json", mcp_port=ctx.b_mcp_port, pat=ctx.bob_pat,
            data_dir=ctx.connector_data_b, ca_file=ctx.connector_ca_b, install_kind="standalone",
        )
        # 当前指针 = B：无 --home 选 B；--home A / 环境变量 A 选 A，不改指针。
        ptr_proc = mcp_config_json(ctx, "config:pointer-json")
        ptr_data = parse_mcp_config_output(ctx, "config:pointer-json", ptr_proc)
        expect_eq(ptr_data.get("url"), f"http://127.0.0.1:{ctx.b_mcp_port}/mcp", "指针默认选择 B 的 mcp url")
        expect_eq((ptr_data.get("headers") or {}).get("Authorization"), f"Bearer {ctx.bob_pat}", "指针默认选择 B 的 PAT")
        env_proc = mcp_config_json(
            ctx, "config:env-a-json", overrides={"FEEDSTOCK_CONNECTOR_HOME": str(ctx.connector_install)}
        )
        env_data = parse_mcp_config_output(ctx, "config:env-a-json", env_proc)
        expect_eq(env_data.get("url"), f"http://127.0.0.1:{ctx.connector_mcp_port}/mcp", "环境变量选择 A 的 mcp url")
        expect_eq((env_data.get("headers") or {}).get("Authorization"), f"Bearer {ctx.alice_pat}", "环境变量选择 A 的 PAT")
        expect_eq(ctx.connector_pointer.read_text(encoding="utf-8").strip(), str(ctx.connector_install_b),
                  "mcp config --home/环境变量不应修改当前指针")
        # 人读输出：含 PAT（按设计并标注敏感）、URL、CA、数据目录、下载命令、mcpServers；不含凭据/私钥/ticket。
        human_proc = mcp_config_proc(ctx, "config:a-human", extra_args=["--home", str(ctx.connector_install)])
        expect_eq(human_proc.returncode, 0, "mcp config 人读退出码")
        expect_eq((human_proc.stderr or "").strip(), "", "mcp config 人读 stderr 应为空")
        htext = human_proc.stdout or ""
        for token in (f"http://127.0.0.1:{ctx.connector_mcp_port}/mcp", "MCP 端口:",
                      f"{ctx.connector_mcp_port}（仅 127.0.0.1", "Host 白名单", "明文 HTTP 回环，无需 CA",
                      ctx.alice_pat, "敏感", "勿写入日志",
                      str(ctx.connector_ca), str(ctx.connector_data), M.MCP_DOWNLOAD_COMMAND,
                      "mcpServers", "mcp config --client", "仅同主机", "ca trust"):
            expect(token in htext, f"mcp config 人读输出缺少 {token!r}")
        expect("https://127.0.0.1" not in htext, "mcp config 人读输出不应再出现 HTTPS MCP URL")
        for forbidden in (ctx.connector_credential, "PRIVATE KEY", ctx.ticket, ctx.bob_pat, ctx.raw_marker):
            expect(forbidden not in htext, "mcp config 人读输出不应包含连接器凭据/私钥/ticket/bob PAT/原文")
        expect('"type"' not in htext, "mcp config 人读示例不应含 type 字段")
        # --client：stdout 仅可直接粘贴的完整 JSON；A/B/--home/环境变量选择一致；
        # 用客户端输出的 url/headers 直接调用 /mcp（initialize/tools/list/搜索/详情）。
        a_client_proc = mcp_config_client(ctx, "config:a-client", extra_args=["--home", str(ctx.connector_install)])
        a_client = parse_mcp_client_output(ctx, "config:a-client", a_client_proc)
        a_entry = M.assert_mcp_client_config_data(
            a_client, label="config:a-client", mcp_port=ctx.connector_mcp_port, pat=ctx.alice_pat,
        )
        expect_eq(a_entry, (a_data.get("mcpServers") or {}).get("feedstock_mcp"),
                  "mcp config --client 的 feedstock_mcp 应与 --json mcpServers 条目一致")
        expect("feedstock 本地 MCP 配置" not in (a_client_proc.stdout or ""),
               "mcp config --client stdout 不应混入人读文本")
        b_client_proc = mcp_config_client(ctx, "config:b-client", extra_args=["--home", str(ctx.connector_install_b)])
        b_client = parse_mcp_client_output(ctx, "config:b-client", b_client_proc)
        M.assert_mcp_client_config_data(
            b_client, label="config:b-client", mcp_port=ctx.b_mcp_port, pat=ctx.bob_pat,
        )
        env_client_proc = mcp_config_client(
            ctx, "config:env-a-client", overrides={"FEEDSTOCK_CONNECTOR_HOME": str(ctx.connector_install)}
        )
        env_client = parse_mcp_client_output(ctx, "config:env-a-client", env_client_proc)
        M.assert_mcp_client_config_data(
            env_client, label="config:env-a-client", mcp_port=ctx.connector_mcp_port, pat=ctx.alice_pat,
        )
        # 直接使用 --client 输出的 url/headers（不再拼 PAT）调用 /mcp，验证整段可直接粘贴使用。
        client_probe = M.McpProbe.from_client_config(a_client, label="client-config")  # HTTP 回环，无需 CA
        client_forbidden = [ctx.alice_pat, ctx.connector_credential, ctx.raw_marker]
        M.expect_mcp_initialize(
            client_probe, ctx.mcp_spec, label="按 --client 配置", req_id=50, forbidden=client_forbidden,
        )
        M.expect_mcp_tools_list(
            client_probe, ctx.mcp_spec, label="按 --client 配置", req_id=51, forbidden=client_forbidden,
        )
        c_search = client_probe.call_tool(
            "feedstock_search_projects", {"q": ctx.project_name, "search_mode": "keyword", "top_k": 5}, req_id=52
        )
        c_search_data = M.expect_tool_success(
            c_search, label="按 --client 配置 search", req_id=52, forbidden=client_forbidden,
        )
        expect(any(it.get("project_id") == ctx.project_id for it in (c_search_data.get("items") or [])),
               "按 --client 配置搜索未命中 alice 项目")
        c_get = client_probe.call_tool("feedstock_get_project", {"project_id": ctx.project_id}, req_id=53)
        c_get_data = M.expect_tool_success(
            c_get, label="按 --client 配置 get_project", req_id=53, forbidden=client_forbidden,
        )
        expect_eq(c_get_data.get("project_id"), ctx.project_id, "按 --client 配置 get_project project_id")
        expect_eq(c_get_data.get("project_name"), ctx.project_name, "按 --client 配置 get_project project_name")
        ctx.mcp_config_report = {
            "json_fields": list(a_data.keys()),
            "url_standalone_a": a_data.get("url"),
            "url_standalone_b": b_data.get("url"),
            "mcp_ports": {"a": ctx.connector_mcp_port, "b": ctx.b_mcp_port},
            "legacy_config_default_port_derivation": "listen_port + 1",
            "invalid_mcp_port_exit_2": True,
            "ca_fingerprint_matches": a_data.get("ca_fingerprint") == H.cert_fingerprint(ctx.connector_ca),
            "download_command": a_data.get("download_command"),
            "client_fields": list(a_client.keys()),
            "client_entry_fields": list(a_entry.keys()),
            "client_used_for_mcp": {"initialize": True, "tools_list": True, "search": True, "get_project": True},
            "multi_instance_selection": "--home > FEEDSTOCK_CONNECTOR_HOME > pointer",
            "human_has_pat_by_design_and_warning": True,
            "offline": True,
        }
        # 离线：停止 A 后 mcp config 仍可输出 A 配置；随后恢复 A。
        stop_a = connector_cli(ctx, "connector:config-stop", ["--home", str(ctx.connector_install), "stop"], timeout=120)
        expect_eq(stop_a.returncode, 0, "mcp config 离线验证 stop A 退出码")
        off_proc = mcp_config_json(ctx, "config:offline-a-json", extra_args=["--home", str(ctx.connector_install)])
        off_data = parse_mcp_config_output(ctx, "config:offline-a-json", off_proc)
        M.assert_mcp_config_data(
            off_data, label="config:offline-a-json", mcp_port=ctx.connector_mcp_port, pat=ctx.alice_pat,
            data_dir=ctx.connector_data, ca_file=ctx.connector_ca, install_kind="standalone",
        )
        start_a = connector_cli(ctx, "connector:config-start", ["--home", str(ctx.connector_install), "start"], timeout=120)
        expect_eq(start_a.returncode, 0, "mcp config 离线验证后 start A 退出码")
        wait_connector_state(ctx, install_dir=ctx.connector_install, want_state="running", want_online=True, timeout=45)
        # 未安装/未 setup：空目录与仅有 install.env 的目录均退出 2，无 JSON stdout、无 PAT 输出。
        empty_dir = ctx.work / "mcp-config-empty"
        empty_dir.mkdir(parents=True, exist_ok=True)
        e_proc = mcp_config_json(ctx, "config:not-installed", extra_args=["--home", str(empty_dir)])
        expect_eq(e_proc.returncode, 2, "未安装目录 mcp config 退出码")
        expect_eq((e_proc.stdout or "").strip(), "", "未安装目录 mcp config stdout 应为空")
        e_err = e_proc.stderr or ""
        expect("install.env" in e_err or "安装" in e_err, "未安装目录错误应说明缺少 install.env/安装")
        ctx.scan_text_secrets("config:not-installed", e_err)
        ec_proc = mcp_config_client(ctx, "config:not-installed-client", extra_args=["--home", str(empty_dir)])
        expect_eq(ec_proc.returncode, 2, "未安装目录 mcp config --client 退出码")
        expect_eq((ec_proc.stdout or "").strip(), "", "未安装目录 mcp config --client stdout 应为空")
        ec_err = ec_proc.stderr or ""
        expect("install.env" in ec_err or "安装" in ec_err, "未安装目录 --client 错误应说明缺少 install.env/安装")
        ctx.scan_text_secrets("config:not-installed-client", ec_err)
        combo_proc = connector_cli(ctx, "config:client-json", ["mcp", "config", "--client", "--json"], scan=False)
        capture_mcp_config(ctx, "config:client-json", combo_proc)
        expect_eq(combo_proc.returncode, 2, "mcp config --client --json 退出码")
        expect_eq((combo_proc.stdout or "").strip(), "", "mcp config --client --json stdout 应为空")
        expect("不能同时使用 --client 与 --json" in (combo_proc.stderr or ""),
               "mcp config --client --json 应提示互斥")
        ctx.scan_text_secrets("config:client-json", combo_proc.stderr or "")
        unsetup_dir = ctx.work / "mcp-config-unsetup"
        (unsetup_dir / "data").mkdir(parents=True, exist_ok=True)
        # 模拟“安装完成但尚未 setup”：有 install.env 与控制入口，但缺 connector.json。
        shutil.copy2(ctx.connector_install / "connector.sh", unsetup_dir / "connector.sh")
        os.chmod(unsetup_dir / "connector.sh", 0o755)
        (unsetup_dir / "install.env").write_text(
            "INSTALL_FORMAT=1\nINSTALL_KIND=standalone\n"
            f"INSTALL_DIR={unsetup_dir}\nCONNECTOR_DATA_DIR={unsetup_dir / 'data'}\nCONNECTOR_PORT=9999\n",
            encoding="utf-8",
        )
        u_proc = mcp_config_json(ctx, "config:not-setup", extra_args=["--home", str(unsetup_dir)])
        expect_eq(u_proc.returncode, 2, "未 setup 目录 mcp config 退出码")
        expect_eq((u_proc.stdout or "").strip(), "", "未 setup 目录 mcp config stdout 应为空")
        u_err = u_proc.stderr or ""
        expect("setup" in u_err and ("connector.json" in u_err or "尚未完成" in u_err),
               "未 setup 错误应提示先完成 setup")
        expect("fspat_" not in u_err, "未 setup 错误不应包含 PAT 字面量")
        ctx.scan_text_secrets("config:not-setup", u_err)
        uc_proc = mcp_config_client(ctx, "config:not-setup-client", extra_args=["--home", str(unsetup_dir)])
        expect_eq(uc_proc.returncode, 2, "未 setup 目录 mcp config --client 退出码")
        expect_eq((uc_proc.stdout or "").strip(), "", "未 setup 目录 mcp config --client stdout 应为空")
        uc_err = uc_proc.stderr or ""
        expect("setup" in uc_err and ("connector.json" in uc_err or "尚未完成" in uc_err),
               "未 setup --client 错误应提示先完成 setup")
        expect("fspat_" not in uc_err, "未 setup --client 错误不应包含 PAT 字面量")
        ctx.scan_text_secrets("config:not-setup-client", uc_err)

        # 旧配置（connector.json 缺 mcp_listen_port）：按 listen_port + 1 推导；非法/冲突/无法推导退出 2 且 stdout 空。
        legacy_dir = ctx.work / "mcp-config-legacy"
        legacy_data = legacy_dir / "data"
        (legacy_data / "secrets").mkdir(parents=True, exist_ok=True)
        shutil.copy2(ctx.connector_install / "connector.sh", legacy_dir / "connector.sh")
        os.chmod(legacy_dir / "connector.sh", 0o755)
        shutil.copy2(ctx.connector_pat, legacy_data / "secrets" / "pat.txt")
        shutil.copy2(ctx.connector_ca, legacy_data / "secrets" / "ca.crt")
        legacy_cfg = json.loads(ctx.connector_config.read_text(encoding="utf-8"))
        legacy_cfg.pop("mcp_listen_port", None)
        legacy_cfg["listen_port"] = 9998
        legacy_cfg["ca_cert_file"] = str(legacy_data / "secrets" / "ca.crt")
        legacy_cfg["storage_dir"] = str(legacy_data / "storage")
        (legacy_data / "connector.json").write_text(
            json.dumps(legacy_cfg, ensure_ascii=False, indent=2), encoding="utf-8"
        )
        (legacy_dir / "install.env").write_text(
            "INSTALL_FORMAT=1\nINSTALL_KIND=standalone\n"
            f"INSTALL_DIR={legacy_dir}\nDATA_DIR={legacy_data}\nCONNECTOR_DATA_DIR={legacy_data}\n"
            "CONNECTOR_PORT=9998\nMCP_PORT=9999\n",
            encoding="utf-8",
        )
        legacy_proc = mcp_config_json(ctx, "config:legacy-default-mcp", extra_args=["--home", str(legacy_dir)])
        legacy_json = parse_mcp_config_output(ctx, "config:legacy-default-mcp", legacy_proc)
        expect_eq(legacy_json.get("url"), "http://127.0.0.1:9999/mcp",
                  "缺 mcp_listen_port 时应按 listen_port + 1 推导 MCP URL")
        M.assert_mcp_config_data(
            legacy_json, label="config:legacy-default-mcp", mcp_port=9999, pat=ctx.alice_pat,
            data_dir=legacy_data, ca_file=legacy_data / "secrets" / "ca.crt", install_kind="standalone",
        )
        for case_name, mutate in (
            ("invalid", lambda c: c.__setitem__("mcp_listen_port", "abc")),
            ("equal-listen", lambda c: c.__setitem__("mcp_listen_port", 9998)),
            ("out-of-range", lambda c: c.__setitem__("mcp_listen_port", 70000)),
            ("listen-65535", lambda c: (c.pop("mcp_listen_port", None), c.__setitem__("listen_port", 65535))),
        ):
            bad_cfg = json.loads(json.dumps(legacy_cfg))
            mutate(bad_cfg)
            (legacy_data / "connector.json").write_text(
                json.dumps(bad_cfg, ensure_ascii=False, indent=2), encoding="utf-8"
            )
            bad_proc = mcp_config_json(ctx, f"config:legacy-{case_name}", extra_args=["--home", str(legacy_dir)])
            expect_eq(bad_proc.returncode, 2, f"mcp config 非法 MCP 端口（{case_name}）退出码")
            expect_eq((bad_proc.stdout or "").strip(), "", f"mcp config 非法 MCP 端口（{case_name}）stdout 应为空")
            berr = bad_proc.stderr or ""
            expect("mcp_listen_port" in berr or "MCP 端口" in berr,
                   f"非法 MCP 端口（{case_name}）错误应说明 mcp_listen_port/MCP 端口")
            ctx.scan_text_secrets(f"config:legacy-{case_name}", berr)

    with ctx.suite.case("2.13b", "全局 CLI ca download/ca trust 实栈：本地 CA/中心获取、默认/--out/--force/--json、只落文件不改系统信任；非 TTY 退出 2、fake root 已信任/失败退出 1+手工命令/--home/未配置实例；连接器停止时可用"):
        ca_dir = ctx.work / "ca-cli"
        ca_cwd = ca_dir / "cwd-default"
        ca_cwd.mkdir(parents=True, exist_ok=True)
        trusted_root = fake_trust_root(ctx, "ca-trusted", ctx.connector_ca, trusted=True)
        untrusted_root = fake_trust_root(ctx, "ca-untrusted", ctx.connector_ca, trusted=False)
        fake_bin = ca_dir / "fake-bin"
        H.make_fake_sudo(fake_bin)
        env_untrusted = trust_env(ctx, untrusted_root, euid="1000", fake_sudo_bin=fake_bin)
        env_trusted = trust_env(ctx, trusted_root, euid="1000")
        fake_anchor = untrusted_root / "usr" / "local" / "share" / "ca-certificates" / "feedstock-connector-ca.crt"
        trusted_anchor = trusted_root / "usr" / "local" / "share" / "ca-certificates" / "feedstock-connector-ca.crt"
        ca_bytes = ctx.connector_ca.read_bytes()
        ca_fp = H.cert_fingerprint(ctx.connector_ca)
        env_before = (ctx.connector_install / "install.env").read_bytes()

        # 停止 A：ca download/ca trust 不要求连接器运行（中心仍可达；B 仍在运行）。
        stop_a = connector_cli(ctx, "ca:stop-a", ["--home", str(ctx.connector_install), "stop"], timeout=120)
        expect_eq(stop_a.returncode, 0, "ca 测试前 stop A 退出码")
        wait_connector_state(ctx, install_dir=ctx.connector_install, want_state="stopped", want_online=False, timeout=45)

        # ca download：默认写当前目录 feedstock-deployment-ca.crt；只落文件，不改系统信任/实例 CA/install.env。
        dl_default = connector_cli(ctx, "ca:download-default", ["--home", str(ctx.connector_install), "ca", "download"],
                                   cwd=ca_cwd)
        expect_eq(dl_default.returncode, 0, "ca download 默认退出码")
        default_file = ca_cwd / "feedstock-deployment-ca.crt"
        expect(default_file.is_file(), "ca download 默认应写当前目录 feedstock-deployment-ca.crt")
        expect_eq(default_file.read_bytes(), ca_bytes, "ca download 默认文件内容应与实例 CA 一致")
        expect_eq(H.mode_of(default_file), 0o644, "ca download 目标文件权限")
        dout = (dl_default.stdout or "") + "\n" + (dl_default.stderr or "")
        ctx.scan_text_secrets("ca:download-default", dout)
        for token in ("已导出部署 CA 到", str(default_file), "SHA-256", ca_fp, "来源", "实例 CA",
                      "未修改系统信任", "feedstock-connector ca trust"):
            expect(token in dout, f"ca download 人读输出缺少 {token!r}")
        expect(not fake_anchor.exists(), "ca download 不应写入系统信任锚文件")
        expect_eq((ctx.connector_install / "install.env").read_bytes(), env_before, "ca download 不应修改 install.env")
        expect_eq(ctx.connector_ca.read_bytes(), ca_bytes, "ca download 不应修改实例 CA")

        # 已存在未 --force：退出 1、保留旧目标、提示 --force。
        stale = b"stale-ca-target-should-not-be-overwritten\n"
        default_file.write_bytes(stale)
        dl_exists = connector_cli(ctx, "ca:download-exists", ["--home", str(ctx.connector_install), "ca", "download"],
                                  cwd=ca_cwd)
        expect_eq(dl_exists.returncode, 1, "ca download 目标已存在退出码")
        expect_eq((dl_exists.stdout or "").strip(), "", "ca download 目标已存在时 stdout 应为空")
        ex_err = dl_exists.stderr or ""
        expect("目标文件已存在" in ex_err and "--force" in ex_err, "ca download 已存在诊断应说明目标已存在与 --force")
        expect_eq(default_file.read_bytes(), stale, "ca download 未 --force 不应覆盖旧目标")
        ctx.scan_text_secrets("ca:download-exists", ex_err)

        # --force --json：四字段/顺序、绝对路径、指纹、来源 instance、字节数；覆盖旧目标。
        dl_force = connector_cli(
            ctx, "ca:download-force-json",
            ["--home", str(ctx.connector_install), "ca", "download", "--force", "--json"], cwd=ca_cwd,
        )
        expect_eq(dl_force.returncode, 0, "ca download --force --json 退出码")
        expect_eq((dl_force.stderr or "").strip(), "", "ca download --force --json stderr 应为空")
        fdata = parse_json_stdout(dl_force, "ca download --force --json")
        H.assert_ca_download_json(fdata, label="ca download --force --json", ca_file=default_file,
                                  sha256=ca_fp, source="instance", bytes_=len(ca_bytes))
        expect_eq(default_file.read_bytes(), ca_bytes, "ca download --force 应恢复正确 CA 内容")
        ctx.scan_text_secrets("ca:download-force-json", dl_force.stdout or "")

        # --out 精确路径、父目录自动创建。
        out_nested = ca_dir / "nested" / "certs" / "deploy-ca.crt"
        expect(not out_nested.parent.exists(), "ca download 前 --out 父目录不应存在")
        dl_out = connector_cli(
            ctx, "ca:download-out-json",
            ["--home", str(ctx.connector_install), "ca", "download", "--out", str(out_nested), "--json"],
            cwd=ctx.connector_cwd,
        )
        expect_eq(dl_out.returncode, 0, "ca download --out 退出码")
        odata = parse_json_stdout(dl_out, "ca download --out --json")
        H.assert_ca_download_json(odata, label="ca download --out --json", ca_file=out_nested,
                                  sha256=ca_fp, source="instance", bytes_=len(ca_bytes))
        expect_eq(out_nested.read_bytes(), ca_bytes, "ca download --out 内容应与实例 CA 一致")
        expect_eq(H.mode_of(out_nested), 0o644, "ca download --out 文件权限")
        ctx.scan_text_secrets("ca:download-out-json", dl_out.stdout or "")

        # 拒绝覆盖实例 secrets/ca.crt。
        dl_self = connector_cli(
            ctx, "ca:download-instance-ca",
            ["--home", str(ctx.connector_install), "ca", "download", "--out", str(ctx.connector_ca), "--json"],
            cwd=ctx.connector_cwd,
        )
        expect_eq(dl_self.returncode, 1, "ca download 覆盖实例 CA 应退出 1")
        expect("不会覆盖实例 CA" in (dl_self.stderr or ""), "ca download 覆盖实例 CA 诊断应说明拒绝覆盖")
        expect_eq(ctx.connector_ca.read_bytes(), ca_bytes, "ca download 拒绝覆盖后实例 CA 应保持不变")
        ctx.scan_text_secrets("ca:download-instance-ca", (dl_self.stdout or "") + (dl_self.stderr or ""))

        # 中心获取：本地 CA 缺失时从 GET /api/v1/ca 获取并用实例 CA 校验 TLS；不重建实例 CA。
        center_target = ca_dir / "from-center.crt"
        tls_ca_copy = ca_dir / "instance-ca-for-tls.crt"
        tls_ca_copy.write_bytes(ca_bytes)
        cfg_bytes_before = ctx.connector_config.read_bytes()
        cfg_mode = H.mode_of(ctx.connector_config)
        cfg_live = json.loads(cfg_bytes_before.decode("utf-8"))
        cfg_live["ca_cert_file"] = str(tls_ca_copy)
        local_ca_backup = ca_dir / "local-ca-backup.crt"
        os.replace(ctx.connector_ca, local_ca_backup)
        try:
            ctx.connector_config.write_text(json.dumps(cfg_live, ensure_ascii=False, indent=2), encoding="utf-8")
            os.chmod(ctx.connector_config, cfg_mode)
            dl_center = connector_cli(
                ctx, "ca:download-from-center",
                ["--home", str(ctx.connector_install), "ca", "download", "--out", str(center_target), "--json"],
                cwd=ctx.connector_cwd,
            )
            expect_eq(dl_center.returncode, 0, "ca download 本地 CA 缺失时应从中心获取成功")
            cdata = parse_json_stdout(dl_center, "ca download 中心获取 --json")
            H.assert_ca_download_json(cdata, label="ca download 中心获取", ca_file=center_target,
                                      sha256=ca_fp, source="center", bytes_=len(ca_bytes))
            expect_eq(center_target.read_bytes(), ca_bytes, "中心获取的 CA 内容应与部署 CA 一致")
            expect(not ctx.connector_ca.exists(), "ca download 中心获取不应重建实例 secrets/ca.crt")
            ctx.scan_text_secrets("ca:download-from-center", (dl_center.stdout or "") + (dl_center.stderr or ""))
        finally:
            ctx.connector_config.write_bytes(cfg_bytes_before)
            os.chmod(ctx.connector_config, cfg_mode)
            os.replace(local_ca_backup, ctx.connector_ca)

        # ca trust 非 TTY 且未 --yes：退出 2、不等待输入、不修改系统信任，提示加 --yes/手工命令。
        t_notty = connector_cli(
            ctx, "ca:trust-notty-json",
            ["--home", str(ctx.connector_install), "ca", "trust", "--json"], overrides=env_untrusted, timeout=60,
        )
        expect_eq(t_notty.returncode, 2, "ca trust 非 TTY 未 --yes 应退出 2")
        expect_eq((t_notty.stderr or "").strip(), "", "ca trust 非 TTY --json stderr 应为空")
        tdata = parse_json_stdout(t_notty, "ca trust 非 TTY --json")
        H.assert_ca_trust_json(tdata, label="ca trust 非 TTY", ca_file=ctx.connector_ca, ca_fingerprint=ca_fp,
                               trusted=False, action="failed", manual_required=True, message_contains=("--yes", "终端"))
        expect(not fake_anchor.exists(), "ca trust 非 TTY 不应写入系统信任锚文件")
        ctx.scan_text_secrets("ca:trust-notty-json", t_notty.stdout or "")

        # ca trust --yes：非 root 且 fake sudo 失败 → 退出 1、如实失败、给出手工命令、不误报、不写 fake root。
        t_yes = connector_cli(
            ctx, "ca:trust-yes-fail-json",
            ["--home", str(ctx.connector_install), "ca", "trust", "--yes", "--json"], overrides=env_untrusted, timeout=60,
        )
        expect_eq(t_yes.returncode, 1, "ca trust --yes 无权限/安装失败应退出 1")
        expect_eq((t_yes.stderr or "").strip(), "", "ca trust --yes --json stderr 应为空")
        ydata = parse_json_stdout(t_yes, "ca trust --yes 失败 --json")
        H.assert_ca_trust_json(ydata, label="ca trust --yes 失败", ca_file=ctx.connector_ca, ca_fingerprint=ca_fp,
                               trusted=False, action="failed", manual_required=True,
                               message_contains=("未安装",))
        expect("sudo install" in (ydata.get("manual_command") or ""), "ca trust 失败手工命令应包含 sudo install")
        expect(str(fake_anchor) in (ydata.get("manual_command") or ""), "手工命令应指向 fake root 锚文件")
        expect(not fake_anchor.exists(), "ca trust --yes 失败不得写入 fake root 锚文件")
        expect_eq(H.env_get(ctx.connector_install / "install.env", "CA_TRUST_STATE"), "not_installed",
                  "ca trust 失败后 install.env CA_TRUST_STATE 应为 not_installed")
        ctx.scan_text_secrets("ca:trust-yes-fail-json", t_yes.stdout or "")

        # fake root 已信任：ca trust --json / 人读均成功 already_trusted，不提示不修改；不要求连接器运行。
        t_trusted = connector_cli(
            ctx, "ca:trust-already-json",
            ["--home", str(ctx.connector_install), "ca", "trust", "--json"], overrides=env_trusted, timeout=60,
        )
        expect_eq(t_trusted.returncode, 0, "ca trust 已信任 --json 退出码")
        expect_eq((t_trusted.stderr or "").strip(), "", "ca trust 已信任 --json stderr 应为空")
        adata = parse_json_stdout(t_trusted, "ca trust 已信任 --json")
        H.assert_ca_trust_json(adata, label="ca trust 已信任", ca_file=ctx.connector_ca, ca_fingerprint=ca_fp,
                               trusted=True, action="already_trusted", store=str(trusted_anchor))
        expect("已受系统信任" in (adata.get("message") or ""), "ca trust 已信任 message 应说明无需安装")
        expect_eq(H.env_get(ctx.connector_install / "install.env", "CA_TRUST_STATE"), "trusted",
                  "ca trust 已信任后 install.env CA_TRUST_STATE 应为 trusted")
        expect(not fake_anchor.exists(), "已信任时不需写 fake root 锚文件")
        ctx.scan_text_secrets("ca:trust-already-json", t_trusted.stdout or "")

        t_human = connector_cli(
            ctx, "ca:trust-already-human",
            ["--home", str(ctx.connector_install), "ca", "trust"], overrides=env_trusted, timeout=60,
        )
        expect_eq(t_human.returncode, 0, "ca trust 已信任人读退出码")
        thout = (t_human.stdout or "") + (t_human.stderr or "")
        expect("已受系统信任" in thout and "无需安装" in thout, "ca trust 已信任人读输出应说明已信任/无需安装")
        expect("是否将部署 CA" not in thout, "已信任时不应再询问确认")
        ctx.scan_text_secrets("ca:trust-already-human", thout)

        # 未配置实例：ca download / ca trust --home 未安装目录均退出 2、stdout 为空、提示安装。
        ca_empty = ca_dir / "empty-instance"
        ca_empty.mkdir(parents=True, exist_ok=True)
        for label, cli_args in (
            ("ca:download-not-installed", ["--home", str(ca_empty), "ca", "download", "--json"]),
            ("ca:trust-not-installed", ["--home", str(ca_empty), "ca", "trust", "--json"]),
        ):
            bad = connector_cli(ctx, label, cli_args, timeout=60)
            expect_eq(bad.returncode, 2, f"{label} 未配置实例退出码")
            expect_eq((bad.stdout or "").strip(), "", f"{label} 未配置实例 stdout 应为空")
            berr = bad.stderr or ""
            expect("install.env" in berr or "安装" in berr, f"{label} 未配置实例错误应说明缺少安装/install.env")
            expect("fspat_" not in berr, f"{label} 未配置实例错误不应包含 PAT 字面量")
            ctx.scan_text_secrets(label, berr)

        # ca 帮助 / 子命令校验；不提供 ca status。
        for label, cli_args in (
            ("ca:help", ["ca", "--help"]),
            ("ca:help-cmd", ["help", "ca"]),
            ("ca:download-help", ["ca", "download", "--help"]),
            ("ca:trust-help", ["ca", "trust", "--help"]),
        ):
            hp = connector_cli(ctx, label, cli_args, timeout=60)
            expect_eq(hp.returncode, 0, f"{label} 退出码")
            htext = (hp.stdout or "") + (hp.stderr or "")
            for token in ("ca download", "ca trust", "--out", "--force", "--yes", "退出码"):
                expect(token in htext, f"{label} 帮助缺少 {token!r}")
        ca_status = connector_cli(ctx, "ca:status-unknown", ["ca", "status"], timeout=60)
        expect_eq(ca_status.returncode, 2, "ca status 未提供应退出 2")
        expect("未知子命令" in (ca_status.stderr or ""), "ca status 应提示未知子命令")
        ctx.scan_text_secrets("ca:status-unknown", (ca_status.stdout or "") + (ca_status.stderr or ""))

        # 恢复 A 运行，继续后续卸载场景。
        start_a = connector_cli(ctx, "ca:start-a", ["--home", str(ctx.connector_install), "start"], timeout=120)
        expect_eq(start_a.returncode, 0, "ca 测试后 start A 退出码")
        wait_connector_state(ctx, install_dir=ctx.connector_install, want_state="running", want_online=True, timeout=45)
        M.expect_mcp_initialize(connector_mcp_probe(ctx, which="a"), ctx.mcp_spec, label="ca 测试后 A", req_id=27)
        ctx.ca_cli_report = {
            "download_json_fields": H.CA_DOWNLOAD_JSON_FIELDS,
            "trust_json_fields": H.CA_TRUST_JSON_FIELDS,
            "download": {"default_cwd": True, "out_nested": True, "force": True,
                         "exists_fails": True, "source_instance": True, "source_center": True,
                         "refuses_instance_ca": True, "only_writes_file": True},
            "trust": {"non_tty_exit_2": True, "yes_failure_exit_1_manual": True,
                      "fake_root_already_trusted": True, "connector_stopped_ok": True,
                      "home_selection": True, "unconfigured_exit_2": True},
            "system_trust_untouched": True,
        }

    with ctx.suite.case("2.14", "卸载：非交互无 --yes 拒绝；默认保留 data/ 且不误删其他实例 CLI/指针；--purge-data --yes 彻底清理"):
        # 当前指针 = B。
        p = connector_cli(ctx, "connector:uninstall-no-yes", ["--home", str(ctx.connector_install), "uninstall"])
        expect_eq(p.returncode, 2, "非交互卸载未 --yes 应退出 2")
        nout = (p.stdout or "") + (p.stderr or "")
        expect("--yes" in nout, "拒绝卸载提示应说明 --yes")
        ctx.scan_text_secrets("connector:uninstall-no-yes", nout)
        for rel in ("app", "connector.sh", "install.env", "data/connector.json"):
            expect((ctx.connector_install / rel).exists(), f"拒绝卸载后不应删除 {rel}")
        expect_eq(ctx.connector_pointer.read_text(encoding="utf-8").strip(), str(ctx.connector_install_b),
                  "拒绝卸载不应修改当前指针")
        # 卸载 A（默认保留 data）：指针指向 B → 保留全局 CLI 与指针
        p = connector_cli(ctx, "connector:uninstall-a", ["--home", str(ctx.connector_install), "uninstall", "--yes"], timeout=120)
        expect_eq(p.returncode, 0, "卸载 A 退出码")
        aout = (p.stdout or "") + (p.stderr or "")
        ctx.scan_text_secrets("connector:uninstall-a", aout)
        expect("数据目录已保留" in aout, "卸载 A 输出应说明数据保留")
        expect("保留全局 CLI" in aout, "指针指向其他实例时应说明保留全局 CLI/指针")
        for rel in ("app", "connector.sh", "install.env", "logs", ".run", "skills"):
            expect(not (ctx.connector_install / rel).exists(), f"卸载 A 后应移除 {rel}")
        for rel in (
            "data/connector.json", "data/secrets/pat.txt", "data/secrets/tls.key",
            f"data/storage/blobs/sha256/{ctx.file_hash}",
        ):
            expect((ctx.connector_install / rel).exists(), f"卸载 A 默认应保留 {rel}")
        expect(ctx.cli_path.is_file(), "指针指向 B 时卸载 A 不应删除全局 CLI")
        for tool in ("feedstock-connector", "feedstock-connector-agent"):
            expect((ctx.connector_cli_dir / tool).is_file(), f"指针指向 B 时卸载 A 不应删除 CLI/agent 入口 {tool}")
        for old_bin in OLD_CONNECTOR_BINS:
            expect(not (ctx.connector_cli_dir / old_bin).exists(), f"不该存在旧 agent 工具 {old_bin}")
        expect_eq(ctx.connector_pointer.read_text(encoding="utf-8").strip(), str(ctx.connector_install_b),
                  "指针指向 B 时卸载 A 不应删除当前指针")
        assert_status_json(ctx, "connector:status-b-after-a-uninstall", install_dir=ctx.connector_install_b,
                           process_state="running", online=True)
        expect(H.port_is_free(ctx.connector_mcp_port), "卸载 A 后 A 的 MCP 端口应释放")
        expect(H.port_is_free(ctx.connector_port), "卸载 A 后 A 的 HTTPS 端口应释放")
        # 卸载 B（--purge-data --yes，指针指向自身）：删除数据/CLI/指针
        p = connector_cli(ctx, "connector:uninstall-b", ["--home", str(ctx.connector_install_b), "uninstall", "--purge-data", "--yes"], timeout=120)
        expect_eq(p.returncode, 0, "卸载 B 退出码")
        bout = (p.stdout or "") + (p.stderr or "")
        ctx.scan_text_secrets("connector:uninstall-b", bout)
        expect("数据目录已删除" in bout, "卸载 B 输出应说明数据删除")
        expect(not ctx.connector_install_b.exists(), "卸载 B 后安装目录应移除")
        expect(not ctx.cli_path.exists(), "卸载 B（指针指向自身）应移除全局 CLI")
        for tool in ("feedstock-connector", "feedstock-connector-agent"):
            expect(not (ctx.connector_cli_dir / tool).exists(),
                   f"卸载 B（指针指向自身）应移除 CLI/agent 入口 {tool}")
        for old_bin in OLD_CONNECTOR_BINS:
            expect(not (ctx.connector_cli_dir / old_bin).exists(), f"卸载后不应残留旧 agent 工具 {old_bin}")
        expect(not ctx.connector_pointer.exists(), "卸载 B（指针指向自身）应移除当前指针")
        expect((ctx.connector_install / "data" / "connector.json").is_file(), "卸载 B 不应删除其他实例保留的数据")
        expect(H.port_is_free(ctx.b_mcp_port), "卸载 B 后 B 的自定义 MCP 端口应释放")
        expect(H.port_is_free(ctx.b_port), "卸载 B 后 B 的 HTTPS 端口应释放")


# ---------------------------------------------------------------------------
# 阶段 3：同目录重跑（禁用签发）与数据保留
# ---------------------------------------------------------------------------
def phase_rerun(ctx: DeployCtx) -> None:
    ca_path = ctx.ca_path
    ca_fp = ctx.ca_fp_main

    with ctx.suite.case("3.1", "同目录重跑安装器（--issuance off）：数据目录/管理员/项目/连接器保留、CA 不变"):
        expect(ctx.admin_client is not None, "管理员会话未建立")
        # 基线确认（重跑前）
        expect_eq(host_data_marker(ctx.install_dir), ctx.data_before, "重跑前数据目录标记")
        before_sha = H.sha256_file(ca_path)
        trusted_root = fake_trust_root(ctx, "center-trusted", ca_path, trusted=True)
        proc = run_installer(
            ctx,
            "install-rerun-off",
            install_base_args(ctx, ctx.install_dir, issuance="off", trust="none"),
            timeout=900,
            env_overrides=trust_env(ctx, trusted_root),
        )
        if proc.returncode != 0:
            raise FatalError(f"同目录重跑（禁用签发）失败: {ctx.fail_tail('install-rerun-off', proc, 40)}")
        rout = (proc.stdout or "") + "\n" + (proc.stderr or "")
        expect("系统信任" in rout and "已信任" in rout, "重跑输出应报告系统信任已信任（fake root 检测）")
        ctx.scan_text_secrets("install-rerun-off", rout)
        state = H.load_env_file(ctx.install_dir / "install.env")
        assert_state_identity(ctx, state, "重跑禁用签发")
        expect_eq(state.get("CA_TRUST_STATE"), "trusted", "重跑（fake root 已信任）CA_TRUST_STATE")
        expect_eq(state.get("CA_TRUST_STORE"), "系统信任库", "重跑（fake root 已信任）CA_TRUST_STORE")
        expect("CA_TRUST_INSTALLED" not in state and "CA_TRUST_FILE" not in state, "重跑 install.env 不应再写旧信任字段")
        expect_eq(state.get("TLS_MODE"), "self-signed", "重跑后 TLS_MODE")
        expect_eq(state.get("ISSUANCE_ENABLED"), "0", "重跑后 ISSUANCE_ENABLED")
        expect_eq(state.get("CA_FINGERPRINT"), ca_fp, "重跑后 CA 指纹应不变")
        expect_eq(H.sha256_file(ca_path), before_sha, "重跑后 CA 证书内容应不变")
        expect((ctx.install_dir / "app" / "docker" / "compose.ca-only.generated.yaml").is_file(), "未启用签发时应生成 CA-only 覆盖文件")
        # 持久化工作目录保留
        expect_eq(host_data_marker(ctx.install_dir), ctx.data_before, "重跑后数据目录标记应不变")
        # 初始密码文件保留
        pw_after = ctx.read_initial_password(ctx.install_dir)
        expect_eq(H.sha256_bytes(pw_after.encode("utf-8")), ctx.initial_pw_hash, "重跑后初始密码文件内容应不变")
        expect_eq(ctx.container_password_mode(ctx.install_dir), "600", "重跑后初始密码文件权限")
        # 管理员与 alice 密码仍有效（新密码），初始密码仍失效
        admin = Client(ctx.web_origin, ctx.web_origin, ca=str(ca_path), name="admin-rerun")
        r = admin.call("POST", "/auth/login", json_body={"username": "admin", "password": ctx.admin_new_pw}, origin=True)
        expect_status(r, 200, label="重跑后 admin 登录")
        expect_eq((r.data or {}).get("password_change_required"), False, "重跑后 admin password_change_required")
        ctx.admin_client = admin
        bad = Client(ctx.web_origin, ctx.web_origin, ca=str(ca_path), name="admin-rerun-init")
        r_old = bad.call("POST", "/auth/login", json_body={"username": "admin", "password": ctx.initial_pw}, origin=True)
        expect_problem(r_old, 401, "auth.invalid_credentials", "重跑后 admin 初始密码仍应失效")
        alice = Client(ctx.web_origin, ctx.web_origin, ca=str(ca_path), name="alice-rerun")
        r_a = alice.call("POST", "/auth/login", json_body={"username": "alice", "password": ctx.alice_new_pw}, origin=True)
        expect_status(r_a, 200, label="重跑后 alice 登录")
        # 连接器与项目数据保留
        detail = connector_detail(ctx)
        expect(detail is not None, "重跑后连接器详情丢失")
        expect_eq((detail.get("owner") or {}).get("user_id"), ctx.alice_user_id, "重跑后连接器 owner")
        patc = Client(ctx.web_origin, ctx.web_origin, ca=str(ca_path), name="alice-pat-rerun")
        patc.bearer = ctx.alice_pat
        r_me = patc.call("POST", "/auth/me")
        expect_status(r_me, 200, label="重跑后 alice PAT 鉴权")
        sr = patc.call("POST", "/search", query={"q": ctx.project_name, "search_mode": "keyword"})
        expect_status(sr, 200, label="重跑后检索")
        card = next((it for it in ((sr.data or {}).get("items") or []) if it.get("project_id") == ctx.project_id), None)
        expect(card is not None, "重跑后检索丢失已接入项目")
        expect_eq(card.get("project_max_classification"), "L1", "重跑后项目密级")
        dr = patc.call("POST", "/projects/detail", query={"project_id": ctx.project_id})
        expect_status(dr, 200, label="重跑后项目详情")
        d = dr.data or {}
        files = {f.get("path"): f for f in (d.get("files") or [])}
        expect(ctx.file_path in files, "重跑后项目文件丢失")
        expect_eq(files[ctx.file_path].get("content_hash"), ctx.file_hash, "重跑后文件 content_hash")
        expect_eq(files[ctx.file_path].get("file_id"), ctx.file_id, "重跑后 file_id 应保留")
        ctx.alice_pat_client = patc
        ctx.cid_main = ctx.center_cid(ctx.install_dir)

    with ctx.suite.case("3.2", "禁用签发：/api/v1/ca 仍可用、CA 私钥不挂载、签发返回 503 connector.certificate_unavailable"):
        ca_path_after = ctx.ca_path
        assert_health(ctx, ca_path_after, "重跑禁用签发")
        assert_center_cert_and_ca(ctx, ca_path_after, ca_fp, "重跑禁用签发", ca_cn="feedstock Deployment CA")
        assert_public_ca(ctx, ca_path_after, ca_fp, "重跑禁用签发")
        cid, env = assert_container_mounts(ctx, "重跑禁用签发", issuance_enabled=False)
        # 宿主机 ca.key 权限 0600（保留但不挂载）；ca.key 不存在时允许（组织 CA 无 CA 私钥情形）。
        ca_key = ctx.install_dir / "app" / "tmp" / "certs" / "ca.key"
        if ca_key.is_file():
            expect_eq(H.mode_of(ca_key), 0o600, "禁用签发时宿主机 ca.key 权限应为 0600")
        # 签发接口必须拒绝且返回契约错误码
        pub_pem = H.spki_public_key(ctx.connector_secrets / "tls.key")
        body = {"schema_version": "1", "public_key_pem": pub_pem, "subject_alt_names": ["dns:localhost", "ip:127.0.0.1"]}
        r = ctx.alice_pat_client.call(
            "POST", "/connectors/certificate/issue",
            query={"connector_id": ctx.connector_id}, json_body=body,
        )
        expect_problem(r, 503, "connector.certificate_unavailable", "禁用签发时签发接口")
        expect("certificate_pem" not in (r.text or ""), "503 响应不应返回证书")
        # 采集重跑后的安装信息/管理入口输出/日志
        collect_stage(ctx, "rerun-off", ctx.install_dir)
        info_txt = (ctx.install_dir / "install-info.txt").read_text(encoding="utf-8", errors="replace")
        expect("未启用" in info_txt or "仅挂载 CA 证书" in info_txt, "install-info.txt 未反映签发已禁用")
        info_proc = ctx.center_sh(ctx.install_dir, "info", label="rerun-off:center.sh-info-2", scan=False)
        expect("未启用" in (info_proc.stdout + info_proc.stderr), "center.sh info 未反映签发已禁用")


# ---------------------------------------------------------------------------
# 阶段 4：组织 CA（org-ca）切换
# ---------------------------------------------------------------------------
def phase_org(ctx: DeployCtx) -> None:
    org_dir = ctx.work / "org-ca"
    org_dir.mkdir(parents=True, exist_ok=True)
    org_key = org_dir / "org-ca.key"
    org_crt = org_dir / "org-ca.crt"
    gen = ctx.run("org-ca:gen-key", ["openssl", "genrsa", "-out", str(org_key), "3072"], scan=False, timeout=60)
    must(gen.returncode == 0, "生成组织 CA 私钥失败")
    req = ctx.run(
        "org-ca:gen-cert",
        ["openssl", "req", "-x509", "-new", "-key", str(org_key), "-sha256", "-days", "3650",
         "-subj", "/CN=feedstock Org Eval CA/O=feedstock/OU=Deployment Eval",
         "-addext", "basicConstraints=critical,CA:TRUE,pathlen:0",
         "-addext", "keyUsage=critical,keyCertSign,cRLSign", "-out", str(org_crt)],
        scan=False, timeout=60,
    )
    must(req.returncode == 0, "生成组织 CA 证书失败")
    os.chmod(org_key, 0o600)
    os.chmod(org_crt, 0o644)
    org_fp = H.cert_fingerprint(org_crt)
    expect(H.HEX64_RE.match(org_fp) is not None, "组织 CA 指纹格式非法")
    expect(org_fp != ctx.ca_fp_main, "组织 CA 指纹不应与自签 CA 相同")

    with ctx.suite.case("4.1", "切换组织 CA（org-ca + --issuance off）：CA 切换、/ca、503、数据保留"):
        proc = run_installer(
            ctx,
            "install-org-ca",
            install_base_args(ctx, ctx.install_dir, issuance="off", tls_mode="org-ca",
                              trust="env", extra=["--ca-cert", str(org_crt), "--ca-key", str(org_key)]),
            timeout=900,
            env_overrides={"CENTER_INSTALL_TRUST_CA": "0"},
        )
        if proc.returncode != 0:
            raise FatalError(f"组织 CA 安装/切换失败: {ctx.fail_tail('install-org-ca', proc, 40)}")
        oout = (proc.stdout or "") + "\n" + (proc.stderr or "")
        expect("系统信任" in oout and "跳过" in oout, "组织 CA 切换（CENTER_INSTALL_TRUST_CA=0）应报告系统信任跳过")
        ctx.scan_text_secrets("install-org-ca", oout)
        state = H.load_env_file(ctx.install_dir / "install.env")
        assert_state_identity(ctx, state, "org-ca")
        expect_eq(state.get("CA_TRUST_STATE"), "skipped", "org-ca（CENTER_INSTALL_TRUST_CA=0）CA_TRUST_STATE")
        expect("deploy-ca.crt" in state.get("CA_TRUST_STORE", ""), "org-ca（CENTER_INSTALL_TRUST_CA=0）CA_TRUST_STORE")
        expect("CA_TRUST_INSTALLED" not in state and "CA_TRUST_FILE" not in state, "org-ca install.env 不应再写旧信任字段")
        expect_eq(state.get("TLS_MODE"), "org-ca", "org-ca TLS_MODE")
        expect_eq(state.get("ISSUANCE_ENABLED"), "0", "org-ca ISSUANCE_ENABLED")
        expect_eq(state.get("CA_FINGERPRINT"), org_fp, "org-ca CA_FINGERPRINT")
        expect_eq(H.cert_fingerprint(ctx.ca_path), org_fp, "org-ca 运行时 CA 指纹")
        expect_eq(H.sha256_file(ctx.ca_path), H.sha256_file(org_crt), "org-ca 运行时 CA 应与组织 CA 一致")
        assert_health(ctx, ctx.ca_path, "org-ca")
        assert_center_cert_and_ca(ctx, ctx.ca_path, org_fp, "org-ca", ca_cn="feedstock Org Eval CA", org=True)
        assert_public_ca(ctx, ctx.ca_path, org_fp, "org-ca")
        cid, env = assert_container_mounts(ctx, "org-ca", issuance_enabled=False)
        ca_key = ctx.install_dir / "app" / "tmp" / "certs" / "ca.key"
        if ca_key.is_file():
            expect_eq(H.mode_of(ca_key), 0o600, "org-ca 禁用签发时宿主机 ca.key 权限应为 0600")
        # 数据保留（工作目录/初始密码/管理员/alice/项目/连接器）
        expect_eq(host_data_marker(ctx.install_dir), ctx.data_before, "org-ca 后数据目录标记应不变")
        pw_after = ctx.read_initial_password(ctx.install_dir)
        expect_eq(H.sha256_bytes(pw_after.encode("utf-8")), ctx.initial_pw_hash, "org-ca 后初始密码文件内容应不变")
        admin = Client(ctx.web_origin, ctx.web_origin, ca=str(ctx.ca_path), name="admin-org")
        r = admin.call("POST", "/auth/login", json_body={"username": "admin", "password": ctx.admin_new_pw}, origin=True)
        expect_status(r, 200, label="org-ca 后 admin 登录")
        ctx.admin_client = admin
        alice = Client(ctx.web_origin, ctx.web_origin, ca=str(ctx.ca_path), name="alice-org")
        r_a = alice.call("POST", "/auth/login", json_body={"username": "alice", "password": ctx.alice_new_pw}, origin=True)
        expect_status(r_a, 200, label="org-ca 后 alice 登录")
        patc = Client(ctx.web_origin, ctx.web_origin, ca=str(ctx.ca_path), name="alice-pat-org")
        patc.bearer = ctx.alice_pat
        r_me = patc.call("POST", "/auth/me")
        expect_status(r_me, 200, label="org-ca 后 alice PAT 鉴权")
        sr = patc.call("POST", "/search", query={"q": ctx.project_name, "search_mode": "keyword"})
        expect_status(sr, 200, label="org-ca 后检索")
        card = next((it for it in ((sr.data or {}).get("items") or []) if it.get("project_id") == ctx.project_id), None)
        expect(card is not None, "org-ca 后已接入项目仍应可检索")
        dr = patc.call("POST", "/projects/detail", query={"project_id": ctx.project_id})
        expect_status(dr, 200, label="org-ca 后项目详情")
        files = {f.get("path"): f for f in ((dr.data or {}).get("files") or [])}
        expect(ctx.file_path in files and files[ctx.file_path].get("content_hash") == ctx.file_hash, "org-ca 后项目文件/哈希应保留")
        detail = connector_detail(ctx)
        expect(detail is not None, "org-ca 后连接器详情丢失")
        expect_eq((detail.get("owner") or {}).get("user_id"), ctx.alice_user_id, "org-ca 后连接器 owner")
        ctx.alice_pat_client = patc
        # 组织 CA 模式下签发仍关闭：503
        pub_pem = H.spki_public_key(ctx.connector_secrets / "tls.key")
        body = {"schema_version": "1", "public_key_pem": pub_pem, "subject_alt_names": ["dns:localhost", "ip:127.0.0.1"]}
        r_issue = patc.call("POST", "/connectors/certificate/issue", query={"connector_id": ctx.connector_id}, json_body=body)
        expect_problem(r_issue, 503, "connector.certificate_unavailable", "org-ca 禁用签发时签发接口")
        collect_stage(ctx, "org-ca", ctx.install_dir)
        info_txt = (ctx.install_dir / "install-info.txt").read_text(encoding="utf-8", errors="replace")
        expect(org_fp in info_txt, "org-ca 后 install-info.txt 未更新 CA 指纹")
        expect("org-ca" in info_txt, "org-ca 后 install-info.txt 未显示 org-ca 模式")


# ---------------------------------------------------------------------------
# 阶段 5：敏感扫描
# ---------------------------------------------------------------------------
def scan_self_test() -> None:
    """扫描器自检（仅合成探针，不含真实秘密）：确认已知秘密与兜底模式都能被检出。"""
    probe = {
        "passwords": ["ScanProbe-Passw0rd"],
        "pats": ["fspat_" + "A" * 24],
        "connector_credentials": ["fsc_" + "B" * 24],
        "tickets": ["fst_" + "C" * 24],
        "raw_markers": ["SCAN-PROBE-RAW-MARKER"],
    }
    text = (
        "ScanProbe-Passw0rd fspat_" + "A" * 24 + " fsc_" + "B" * 24 + " fst_" + "C" * 24
        + " SCAN-PROBE-RAW-MARKER eyJhbGciOiJub25lIn0.eyJzdWIiOiJwcm9iZSJ9.c2ln -----BEGIN PRIVATE KEY-----"
    )
    counts = H.scan_text(text, probe, H.PATTERNS_DEFAULT)
    for cat in ("passwords", "pats", "connector_credentials", "tickets", "raw_markers",
                "pattern:fspat", "pattern:fsc", "pattern:fst", "pattern:jwt", "pattern:private_key"):
        expect(counts.get(cat, 0) >= 1, f"扫描器自检未命中 {cat}（扫描逻辑可能失效）")
    # connector.json 例外模式：允许自身 fsc_ 凭据，但必须检出 PAT 与私钥。
    cj_text = '{"credential":"fsc_' + "B" * 24 + '","x":"fspat_' + "A" * 24 + '","k":"-----BEGIN PRIVATE KEY-----"}'
    cj_counts = H.scan_text(cj_text, {k: v for k, v in probe.items() if k != "connector_credentials"}, H.PATTERNS_CONNECTOR_JSON)
    expect(cj_counts.get("pattern:fspat", 0) >= 1, "connector.json 模式未检出 PAT")
    expect(cj_counts.get("pattern:private_key", 0) >= 1, "connector.json 模式未检出私钥标记")
    expect("pattern:fsc" not in cj_counts, "connector.json 模式不应把自身 fsc_ 凭据判为命中")


def phase_scan(ctx: DeployCtx) -> None:
    with ctx.suite.case("5.1", "敏感扫描：输出/日志/info/配置无密码、PAT、连接器凭据、ticket、私钥与原文标记"):
        scan_self_test()
        # 把当前安装日志目录与 connector.json 也加入扫描目标（connector.json 例外：允许自身 fsc_ 凭据）。
        log_dir = ctx.install_dir / "app" / "tmp" / "logs"
        existing_labels = {lbl for lbl, _, _ in ctx.captures}
        if log_dir.is_dir():
            for p in sorted(log_dir.iterdir()):
                if p.is_file():
                    lbl = f"final:install-log:{p.name}"
                    if lbl not in existing_labels:
                        try:
                            ctx.capture(lbl, p.read_text(encoding="utf-8", errors="replace"))
                        except OSError:
                            pass
        # 连接器日志若仍在则补采；卸载后已移除的日志已由阶段 2 采集。
        for inst_tag, inst in (("a", ctx.connector_install), ("b", ctx.connector_install_b)):
            capture_instance_logs(ctx, inst_tag, inst)
        if ctx.connector_config.is_file():
            ctx.capture("final:connector.json", ctx.connector_config.read_text(encoding="utf-8", errors="replace"), mode="connector_json")
        for rel in ("install-info.txt", "install.env"):
            p = ctx.connector_install / rel
            if p.is_file():
                ctx.capture(f"final:connector:{rel}", p.read_text(encoding="utf-8", errors="replace"))

        secrets_map = {cat: sorted(vals) for cat, vals in ctx.secret_cats.items() if vals}
        # 兜底：若尚未登记某些秘密（例如失败前），从 center.env 补登。
        env = H.load_env_file(ctx.install_dir / "center.env")
        if env.get("JWT_SECRET"):
            secrets_map.setdefault("jwt_secret", [])
            if env["JWT_SECRET"] not in secrets_map["jwt_secret"]:
                secrets_map["jwt_secret"].append(env["JWT_SECRET"])
        if env.get("POSTGRES_PASSWORD"):
            secrets_map.setdefault("db_passwords", [])
            if env["POSTGRES_PASSWORD"] not in secrets_map["db_passwords"]:
                secrets_map["db_passwords"].append(env["POSTGRES_PASSWORD"])

        total: dict[str, int] = {}
        per_label: dict[str, dict[str, int]] = {}
        for label, text, mode in ctx.captures:
            if mode == "connector_json":
                sm = {k: v for k, v in secrets_map.items() if k != "connector_credentials"}
                patterns = H.PATTERNS_CONNECTOR_JSON
            elif mode == "mcp_config":
                # `mcp config` 输出按设计含 PAT（Authorization / headers / mcpServers）；其余秘密仍须为 0 命中。
                sm = {k: v for k, v in secrets_map.items() if k != "pats"}
                patterns = tuple(p for p in H.PATTERNS_DEFAULT if p != "pattern:fspat")
            else:
                sm = secrets_map
                patterns = H.PATTERNS_DEFAULT
            counts = H.scan_text(text, sm, patterns)
            if counts:
                per_label[label] = counts
                for k, v in counts.items():
                    total[k] = total.get(k, 0) + v

        # agent CLI 输出（标签以 agent: 开头）不得含自身凭据/配置/秘密路径/旧命令模式。
        agent_own_bad: list[str] = []
        agent_capture_count = 0
        for label, text, mode in ctx.captures:
            if not label.startswith("agent:"):
                continue
            agent_capture_count += 1
            # 捕获首行是测试命令（含 --work-root 参数），自身凭据/路径检查只看命令输出部分。
            body = text.split("\n", 1)[1] if text.startswith("$ ") and "\n" in text else text
            if AGENT_OWN_FORBIDDEN_RE.search(body):
                agent_own_bad.append(label)
            for p in (str(ctx.connector_data), str(ctx.connector_data / "secrets"),
                      str(ctx.connector_data_b), str(ctx.connector_data_b / "secrets")):
                if p in body:
                    agent_own_bad.append(label + ":path")
        expect(agent_capture_count >= 10, f"agent CLI 捕获目标数量不足（{agent_capture_count}）")
        expect(not agent_own_bad,
               f"agent CLI 输出命中自身凭据/配置/旧命令/秘密路径模式: {sorted(set(agent_own_bad))[:8]}")

        # `mcp config` 输出按设计含 PAT：内存捕获参与契约断言，但落盘捕获副本必须已脱敏；
        # 任何捕获/日志文件都不得出现 PAT 明文或私钥标记。
        mcp_config_targets = sum(1 for _, _, mode in ctx.captures if mode == "mcp_config")
        expect(mcp_config_targets >= 3, "应至少有 mcp config JSON/人读/离线捕获目标")
        for p in sorted(ctx.captures_dir.glob("*.log")):
            ctext = p.read_text(encoding="utf-8", errors="replace")
            for pat_val in (ctx.alice_pat, ctx.bob_pat):
                if pat_val:
                    expect(pat_val not in ctext, f"捕获/日志文件 {p.name} 不得包含 PAT 明文（mcp config 落盘须脱敏）")
            expect("fspat_" not in ctext, f"捕获/日志文件 {p.name} 不得包含 fspat_ 令牌")
            expect("PRIVATE KEY" not in ctext, f"捕获/日志文件 {p.name} 不得包含私钥标记")

        # 额外断言：connector.json 合法包含自身凭据、但不含 PAT/密码/私钥/原文标记。
        if ctx.connector_config.is_file():
            cj = ctx.connector_config.read_text(encoding="utf-8", errors="replace")
            expect(ctx.connector_credential and ctx.connector_credential in cj, "connector.json 应包含自身连接器凭据")
            expect("fspat_" not in cj, "connector.json 不应包含 PAT")
            expect("PRIVATE KEY" not in cj, "connector.json 不应包含私钥")
            expect(ctx.raw_marker not in cj, "connector.json 不应包含原文标记")

        ctx.scan_targets_count = len(ctx.captures)
        ctx.scan_result = {
            "targets": len(ctx.captures),
            "agent_cli_targets": agent_capture_count,
            "agent_cli_own_credential_leak": False,
            "mcp_config_targets_excluded_for_pat_only": mcp_config_targets,
            "secret_categories": {k: len(v) for k, v in sorted(secrets_map.items())},
            "patterns": sorted(H.TOKEN_PATTERNS.keys()),
            "capture_files_pat_redacted": True,
            "hits": total,
        }
        if total:
            lines = H.format_scan_counts(total)
            sample = sorted(per_label.keys())[:8]
            raise AssertionError(
                "敏感扫描命中（仅类别/数量）：\n" + "\n".join(lines) + f"\n命中目标示例（前 {len(sample)} 个）: {sample}"
            )
        print(f"  敏感扫描: {len(ctx.captures)} 个目标 / {sum(len(v) for v in secrets_map.values())} 条已知秘密 / "
              f"{len(H.TOKEN_PATTERNS)} 类兜底模式 → 0 命中", flush=True)


# ---------------------------------------------------------------------------
# 主流程
# ---------------------------------------------------------------------------
def write_report(ctx: DeployCtx, fatal: str | None = None) -> None:
    report = {
        "run_id": ctx.run_id,
        "passed": ctx.suite.passed,
        "failed": ctx.suite.failed_count,
        "failed_ids": ctx.suite.failed,
        "duration_s": ctx.suite.duration_s,
        "fatal": ctx.redact(fatal) if fatal else None,
        "artifacts": ctx.artifact_summary(),
        "install_state": {k: v for k, v in ctx.state_main.items() if k in (
            "PROJECT_NAME", "COMPOSE_NETWORK", "CENTER_PORT", "ACCESS_HOST", "WEB_ORIGIN",
            "TLS_MODE", "ISSUANCE_ENABLED", "CA_FINGERPRINT", "SOURCE_VERSION", "SOURCE_APP_VERSION", "SOURCE_COMMIT",
        )},
        "connector_install_state": {k: v for k, v in ctx.connector_state.items() if k in (
            "INSTALL_FORMAT", "INSTALL_KIND", "INSTALL_DIR", "DATA_DIR", "CONNECTOR_DATA_DIR",
            "CONNECTOR_PORT", "MCP_PORT", "CA_TRUST_STATE", "CA_TRUST_STORE", "SOURCE_VERSION", "SOURCE_APP_VERSION", "SOURCE_COMMIT",
            "INSTALLED_AT", "GLOBAL_CLI_PATH",
        )},
        "connector_observed": {
            "install_kind": ctx.connector_state.get("INSTALL_KIND", ""),
            "pointer_path": str(ctx.connector_pointer),
            "pointer_mode": oct(H.mode_of(ctx.connector_pointer)) if ctx.connector_pointer.exists() else "removed",
            "cli_path": str(ctx.cli_path),
            "cli_removed_after_purge": not ctx.cli_path.exists(),
            "a_data_retained_after_default_uninstall": (ctx.connector_install / "data" / "connector.json").is_file(),
        },
        "mcp": ctx.mcp_report,
        "mcp_config": ctx.mcp_config_report,
        "download_cli": ctx.download_report,
        "ca_cli": ctx.ca_cli_report,
        "uncovered_manual_items": [
            "Windows 原生安装/升级/托盘/全局 CLI PATH 与冲突交互/指针 ACL/卸载归属清理、Windows 本地 HTTP /mcp、mcp config/download、ca download/ca trust 与证书存储（仅静态结构/模板检查）",
            "Linux 真实 root 或免密 sudo 写入系统信任的成功路径（自动化用 fake root 覆盖已信任/失败/跳过分支与 fake sudo 失败，不写宿主信任）",
            "真实业务语料检索验收（L5）",
            "人工验收环境 tmp/acceptance/feedstock-demo 不随本验证自动更新",
            "MCP 非 loopback 请求：独立包 MCP 端口仅绑定 127.0.0.1，通过 ss 监听地址与非 loopback TCP 连接拒绝验证；容器/单测补充",
        ],
        "scan": ctx.scan_result,
        "cases": ctx.suite.cases,
    }
    try:
        p = ctx.work / "report.json"
        p.write_text(json.dumps(report, ensure_ascii=False, indent=2), encoding="utf-8")
        os.chmod(p, 0o600)
    except OSError:
        pass


def summary(ctx: DeployCtx) -> None:
    s = ctx.suite
    art = ctx.artifact_summary()
    print("\n================ 部署验证汇总 ================", flush=True)
    print(f"run_id: {ctx.run_id}  耗时: {s.duration_s}s  通过: {s.passed}  失败: {s.failed_count}", flush=True)
    print(f"中心: project={ctx.project} origin={ctx.web_origin} version={art['center_version']} commit={art['center_commit']}", flush=True)
    print(f"连接器包: linux_sha256={art['connector_linux_sha256']} windows_sha256={art['connector_windows_sha256']} "
          f"release={art['connector_release']} commit={art['connector_commit']}", flush=True)
    print(f"中心离线镜像包 sha256={art['center_sha256']}", flush=True)
    if ctx.connector_state:
        print(f"连接器独立包: kind={ctx.connector_state.get('INSTALL_KIND')} "
              f"cli={ctx.connector_state.get('GLOBAL_CLI_PATH')} "
              f"pointer_mode={oct(H.mode_of(ctx.connector_pointer.parent)) if ctx.connector_pointer.parent.exists() else 'n/a'}",
              flush=True)
    if ctx.mcp_report:
        tools = ",".join(ctx.mcp_report.get("tools") or [])
        print(f"本地 MCP: endpoint={ctx.mcp_report.get('endpoint')} tools=[{tools}] "
              f"https_endpoint={ctx.mcp_report.get('https_endpoint', 'n/a')} "
              f"l2_request_access={(ctx.mcp_report.get('l2_request_access') or {}).get('state', 'n/a')} "
              f"logs_no_sensitive={ctx.mcp_report.get('logs_no_sensitive', 'n/a')}", flush=True)
    if ctx.ca_cli_report:
        print(f"CLI ca: download={ctx.ca_cli_report.get('download')} "
              f"trust={ctx.ca_cli_report.get('trust')}", flush=True)
    if ctx.download_report:
        print(f"CLI download: bytes={ctx.download_report.get('bytes')} sha256={ctx.download_report.get('sha256')}", flush=True)
    if ctx.mcp_config_report:
        print(f"mcp config: fields={len(ctx.mcp_config_report.get('json_fields') or [])} "
              f"multi_instance={ctx.mcp_config_report.get('multi_instance_selection')} "
              f"ca_fingerprint_matches={ctx.mcp_config_report.get('ca_fingerprint_matches')}", flush=True)
    if ctx.scan_result:
        print(f"敏感扫描: targets={ctx.scan_result.get('targets')} "
              f"mcp_config_targets（仅 PAT 例外）={ctx.scan_result.get('mcp_config_targets_excluded_for_pat_only')} "
              f"hits={ctx.scan_result.get('hits')}", flush=True)
    if s.failed:
        print("失败用例: " + ", ".join(s.failed), flush=True)
        for c in s.cases:
            if not c["ok"]:
                print(f"  - {c['id']} {c['desc']}: {c['error']}", flush=True)
    print("==============================================", flush=True)


def main(argv: list[str]) -> int:
    ap = argparse.ArgumentParser(description="部署验证与回归（Linux 自动化；由 scripts/e2e-installers.sh 调用）")
    ap.add_argument("--work-dir", required=True)
    ap.add_argument("--install-dir", required=True)
    ap.add_argument("--center-package", required=True)
    ap.add_argument("--connector-linux", required=True)
    ap.add_argument("--connector-windows", required=True)
    ap.add_argument("--center-port", type=int, required=True)
    ap.add_argument("--connector-port", type=int, required=True)
    ap.add_argument("--project", required=True)
    ap.add_argument("--access-host", default="127.0.0.2")
    args = ap.parse_args(argv)

    ctx = DeployCtx(args)
    fatal: str | None = None
    rc = 1
    try:
        preflight(ctx)
        if ctx.suite.failed_count:
            raise FatalError("预检失败，终止后续阶段")
        phase_install(ctx)
        phase_connector(ctx)
        phase_rerun(ctx)
        phase_org(ctx)
        phase_scan(ctx)
        rc = 0 if ctx.suite.failed_count == 0 else 1
    except FatalError as e:
        fatal = str(e)
        print(f"[FATAL] {ctx.redact(fatal)}", file=sys.stderr, flush=True)
        rc = 2
    except KeyboardInterrupt:
        fatal = "interrupted"
        print("中断：用户取消", file=sys.stderr, flush=True)
        rc = 130
    except Exception as e:  # noqa: BLE001
        fatal = f"{type(e).__name__}: {e}"
        print(f"[FATAL] {ctx.redact(fatal)}", file=sys.stderr, flush=True)
        rc = 2
    finally:
        try:
            ctx.stop_connector(capture_log=True)
        except Exception:  # noqa: BLE001
            pass
        try:
            write_report(ctx, fatal)
        except Exception:  # noqa: BLE001
            pass
        summary(ctx)
        if rc == 0 and ctx.suite.failed_count > 0:
            rc = 1
    return rc


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
