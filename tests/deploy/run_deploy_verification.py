#!/usr/bin/env python3
"""部署验证与回归（Linux 自动化）。

由 `scripts/e2e-installers.sh` 调用。流程：
  1. 从发布包（scripts/package-center.sh 产物）在独立目录/Compose 项目/端口/持久化工作目录安装中心；
     验证健康、权限、证书 SAN、CA 指纹、公开 /api/v1/ca、初始密码、CA 私钥只读挂载。
  2. 用 Linux 连接器包对中心执行非交互 setup（下载 CA 核对指纹、数据源账户
     alice 登录/强制改密、创建 PAT 与连接器、自动申请证书）→ serve → ingest L1 夹具 →
     中心检索/详情 → fetch-ticket → 直连连接器下载并校验 SHA-256 → 停止 serve。
  3. 同目录重跑安装器（禁用签发 + --no-build）：验证持久化工作目录/数据保留、/ca 仍可用、
     不挂载 CA 私钥、签发返回 503 connector.certificate_unavailable。
  4. 切换组织 CA（org-ca + --no-build）：验证 CA 切换、/ca、禁用签发拒绝、数据保留。
  5. 错误路径：安装端口占用（安装器）、CA 指纹不符（连接器 setup），要求明确退出码与脱敏诊断。
  6. 敏感扫描：安装器/setup/serve/ingest 输出与日志、install-info/install.env、center.sh 输出、
     容器日志、connector.json（允许自身连接器凭据）不含密码/PAT/凭据/ticket/私钥/原文标记。

本脚本不修改产品实现、不触碰开发栈（feedstock）与人工验收栈（feedstock-demo）；
清理与残留校验由 scripts/e2e-installers.sh 负责。
"""
from __future__ import annotations

import argparse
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
import uuid
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
sys.path.insert(0, str(HERE.parent / "e2e"))

import deploy_helpers as H  # noqa: E402
import e2e_common  # noqa: E402
from e2e_common import (  # noqa: E402
    Client,
    FatalError,
    Suite,
    expect,
    expect_eq,
    expect_field,
    expect_problem,
    expect_status,
    http_request,
    register_secret,
)

ROOT = HERE.parent.parent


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
        for d in (self.captures_dir, self.secrets_dir, self.logs_dir, self.run_dir):
            d.mkdir(parents=True, exist_ok=True)
        os.chmod(self.secrets_dir, 0o700)

        self.suite = Suite()
        self.secret_cats: dict[str, set[str]] = {}
        self.captures: list[tuple[str, str, str]] = []
        self.connector_proc: subprocess.Popen | None = None
        self.connector_log_path = self.logs_dir / "connector-serve.log"
        self.connector_pid_path = self.run_dir / "connector.pid"
        self.connector_logf = None

        self.run_id = secrets.token_hex(4)
        self.raw_marker = f"FEEDSTOCK-DEPLOY-RAW-{self.run_id.upper()}"
        self.add_secret("raw_markers", self.raw_marker)
        self.admin_new_pw = f"DeployE2e-Admin-{secrets.token_hex(6)}"
        self.alice_new_pw = f"DeployE2e-Alice-{secrets.token_hex(6)}"
        self.add_secret("passwords", self.admin_new_pw)
        self.add_secret("passwords", self.alice_new_pw)

        # 运行期填充
        self.center_pkg_dir: Path | None = None
        self.center_script: Path | None = None
        self.release_info: dict[str, str] = {}
        self.connector_build: dict = {}
        self.windows_info: dict = {}
        self.wrapper: Path | None = None
        self.state_main: dict[str, str] = {}
        self.ca_path: Path = self.install_dir / "app" / "tmp" / "certs" / "ca.crt"
        self.connector_dir = self.work / "connector"
        self.connector_config = self.connector_dir / "connector.json"
        self.connector_secrets = self.connector_dir / "secrets"
        self.connector_ca = self.connector_secrets / "ca.crt"
        self.connector_pat = self.connector_secrets / "pat.txt"
        self.connector_id = ""
        self.connector_credential = ""
        self.alice_pat = ""
        self.alice_user_id = ""
        self.alice_initial_pw = ""
        self.admin_initial_pw = ""
        self.initial_pw = ""
        self.initial_pw_hash = ""
        self.admin_client: Client | None = None
        self.alice_pat_client: Client | None = None
        self.project_id = ""
        self.project_name = "部署验证夹具"
        self.file_id = ""
        self.file_path = "规范/部署验证说明.md"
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
            p.write_text(text, encoding="utf-8")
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
        return env

    def run(self, label: str, args: list[str], *, cwd: Path | str | None = None, timeout: float = 180,
            scan: bool = True, mode: str = "default") -> subprocess.CompletedProcess:
        proc = subprocess.run(
            args,
            cwd=str(cwd) if cwd is not None else None,
            env=self.docker_env(),
            capture_output=True,
            text=True,
            timeout=timeout,
        )
        if scan:
            combined = f"$ {' '.join(args)}\n--- stdout ---\n{proc.stdout}\n--- stderr ---\n{proc.stderr}\n"
            self.capture(label, combined, mode)
        return proc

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
    def stop_connector(self, *, capture_log: bool = True) -> None:
        proc = self.connector_proc
        if proc is not None:
            if proc.poll() is None:
                try:
                    os.killpg(os.getpgid(proc.pid), signal.SIGTERM)
                except Exception:  # noqa: BLE001
                    try:
                        proc.terminate()
                    except Exception:  # noqa: BLE001
                        pass
                deadline = time.time() + 10
                while time.time() < deadline and proc.poll() is None:
                    time.sleep(0.2)
                if proc.poll() is None:
                    try:
                        os.killpg(os.getpgid(proc.pid), signal.SIGKILL)
                    except Exception:  # noqa: BLE001
                        try:
                            proc.kill()
                        except Exception:  # noqa: BLE001
                            pass
                    try:
                        proc.wait(timeout=5)
                    except Exception:  # noqa: BLE001
                        pass
        self.connector_proc = None
        if self.connector_logf is not None:
            try:
                self.connector_logf.close()
            except Exception:  # noqa: BLE001
                pass
            self.connector_logf = None
        try:
            self.connector_pid_path.unlink()
        except OSError:
            pass
        if capture_log and self.connector_log_path.is_file():
            try:
                os.chmod(self.connector_log_path, 0o600)
                text = self.connector_log_path.read_text(encoding="utf-8", errors="replace")
                self.capture("connector:serve-log", text)
            except OSError:
                pass

    def artifact_summary(self) -> dict:
        return {
            "center_package": mask_path(self.center_package),
            "center_version": self.release_info.get("version", ""),
            "center_commit": self.release_info.get("commit", ""),
            "center_sha256": H.sha256_file(self.center_package) if self.center_package.is_file() else "",
            "connector_linux": mask_path(self.connector_linux),
            "connector_linux_sha256": H.sha256_file(self.connector_linux) if self.connector_linux.is_file() else "",
            "connector_windows": mask_path(self.connector_windows),
            "connector_windows_sha256": H.sha256_file(self.connector_windows) if self.connector_windows.is_file() else "",
            "connector_build_commit": self.connector_build.get("commit", ""),
            "connector_node_version": self.connector_build.get("node_version", ""),
            "windows_structure": self.windows_info,
        }


# ---------------------------------------------------------------------------
# 预检
# ---------------------------------------------------------------------------
def preflight(ctx: DeployCtx) -> None:
    with ctx.suite.case("0.1", "预检：发布包/连接器包/Windows 产物、端口空闲、无本项目残留"):
        for p in (ctx.center_package, ctx.connector_linux, ctx.connector_windows):
            must(p.is_file() and p.stat().st_size > 0, f"缺少产物: {mask_path(p)}")
        must(H.port_is_free(ctx.center_port), f"中心端口 {ctx.center_port} 已被占用；请使用 --center-port 指定空闲端口")
        must(H.port_is_free(ctx.connector_port), f"连接器端口 {ctx.connector_port} 已被占用；请使用 --connector-port 指定空闲端口")
        stale = ctx.stale_resources()
        must(not stale, f"检测到 {ctx.project} 残留资源（{', '.join(stale)}）；请先清理或加 --reset-stale")

        # 解压中心发布包
        dst = ctx.work / "center-pkg"
        if dst.exists():
            shutil.rmtree(dst)
        dst.mkdir(parents=True)
        proc = ctx.run("preflight:untar-center-package", ["tar", "-xzf", str(ctx.center_package), "-C", str(dst)], timeout=120)
        must(proc.returncode == 0, "解压中心发布包失败")
        tops = [p for p in dst.iterdir() if p.is_dir()]
        must(len(tops) == 1, "中心发布包顶层目录不唯一")
        ctx.center_pkg_dir = tops[0]
        ctx.center_script = ctx.center_pkg_dir / "scripts" / "install-center.sh"
        must(ctx.center_script.is_file(), "中心发布包缺少 scripts/install-center.sh")
        must((ctx.center_pkg_dir / "RELEASE-INFO").is_file(), "中心发布包缺少 RELEASE-INFO")
        ctx.release_info = H.load_env_file(ctx.center_pkg_dir / "RELEASE-INFO")
        expect(ctx.release_info.get("name") == "feedstock-center", "RELEASE-INFO name 非 feedstock-center")
        commit = ctx.release_info.get("commit", "").lower()
        must(bool(re.match(r"^[0-9a-f]{40}$", commit)), "RELEASE-INFO commit 非 40 位 SHA-1")
        expect_eq(ctx.release_info.get("version"), commit[:9], "RELEASE-INFO version 与 commit 不一致")

        # 解压 Linux 连接器包
        ldst = ctx.work / "connector-pkg"
        if ldst.exists():
            shutil.rmtree(ldst)
        ldst.mkdir(parents=True)
        proc = ctx.run("preflight:untar-connector-linux", ["tar", "-xzf", str(ctx.connector_linux), "-C", str(ldst)], timeout=120)
        must(proc.returncode == 0, "解压 Linux 连接器包失败")
        wrappers = sorted(ldst.glob("*/bin/feedstock-connector"))
        must(len(wrappers) == 1, "Linux 连接器包中未找到唯一入口 bin/feedstock-connector")
        ctx.wrapper = wrappers[0]
        must(os.access(ctx.wrapper, os.X_OK), "连接器包入口不可执行")
        build_info = sorted(ldst.glob("*/BUILD-INFO.json"))
        must(len(build_info) == 1, "Linux 连接器包缺少 BUILD-INFO.json")
        ctx.connector_build = json.loads(build_info[0].read_text(encoding="utf-8"))

        # Windows 产物：只做结构/完整性检查，不在 Linux 上执行。
        ctx.windows_info = H.inspect_zip(
            ctx.connector_windows,
            [
                "feedstock-connector.cmd",
                "feedstock-connector.ps1",
                "runtime/node.exe",
                "dist/cli.js",
                "dist/server.js",
                "config.example.json",
                "BUILD-INFO.json",
            ],
        )
        expect(ctx.windows_info["entries"] >= 20, "Windows 包条目数量异常")
        expect(ctx.windows_info["sha256"] and len(ctx.windows_info["sha256"]) == 64, "Windows 包 sha256 非法")

        # 连接器包构建 commit 与当前 HEAD 的关系（不阻断，只记录并在明显过期时失败）。
        head = subprocess.run(["git", "-C", str(ROOT), "rev-parse", "HEAD"], capture_output=True, text=True, timeout=30)
        pkg_commit = ctx.connector_build.get("commit", "")
        ctx.artifact_summary()  # 填充/验证哈希读取
        if head.returncode == 0 and pkg_commit:
            diff = subprocess.run(["git", "-C", str(ROOT), "diff", "--quiet", pkg_commit, "HEAD", "--", "src/connector"], capture_output=True, timeout=30)
            dirty = subprocess.run(["git", "-C", str(ROOT), "status", "--porcelain", "--", "src/connector"], capture_output=True, text=True, timeout=30)
            expect(diff.returncode == 0 and not dirty.stdout.strip(), "连接器包基于旧实现（src/connector 与包内 commit 不一致）；请重建连接器包")

        # 记录预检摘要（非秘密；不写日志文件内容）。
        summary = {
            "center_version": ctx.release_info.get("version"),
            "center_commit": ctx.release_info.get("commit"),
            "connector_build_commit": ctx.connector_build.get("commit"),
            "connector_node_version": ctx.connector_build.get("node_version"),
            "connector_linux_sha256": H.sha256_file(ctx.connector_linux),
            "connector_windows_sha256": ctx.windows_info.get("sha256"),
            "windows_entries": ctx.windows_info.get("entries"),
            "center_port": ctx.center_port,
            "connector_port": ctx.connector_port,
            "project": ctx.project,
        }
        ctx.capture("preflight:summary", json.dumps(summary, ensure_ascii=False, indent=2))
        print(f"  产物: center={summary['center_version']} connector={summary['connector_build_commit']} "
              f"windows_entries={summary['windows_entries']}", flush=True)


# ---------------------------------------------------------------------------
# 阶段 1：中心安装 + 布局/证书/密码/签发开启
# ---------------------------------------------------------------------------
def run_installer(ctx: DeployCtx, label: str, args: list[str], *, timeout: float = 1500) -> subprocess.CompletedProcess:
    cmd = ["bash", str(ctx.center_script), "--non-interactive", *args]
    return ctx.run(label, cmd, cwd=ctx.center_pkg_dir, timeout=timeout)


def install_base_args(ctx: DeployCtx, install_dir: Path, *, issuance: str, tls_mode: str = "self-signed",
                      build: bool = True, extra: list[str] | None = None,
                      port: int | None = None) -> list[str]:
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
    if not build:
        args.append("--no-build")
    if extra:
        args.extend(extra)
    return args


def assert_state_identity(ctx: DeployCtx, state: dict[str, str], stage: str) -> None:
    expect_eq(state.get("PROJECT_NAME"), ctx.project, f"{stage} PROJECT_NAME")
    expect_eq(state.get("COMPOSE_NETWORK"), ctx.project, f"{stage} COMPOSE_NETWORK")
    expect_eq(state.get("CENTER_PORT"), str(ctx.center_port), f"{stage} CENTER_PORT")
    expect_eq(state.get("ACCESS_HOST"), ctx.access_host, f"{stage} ACCESS_HOST")
    expect_eq(state.get("WEB_ORIGIN"), ctx.web_origin, f"{stage} WEB_ORIGIN")
    expect_eq(state.get("SOURCE_VERSION"), ctx.release_info.get("version"), f"{stage} SOURCE_VERSION")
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
                install_base_args(ctx, ctx.work / "install-port-conflict", issuance="off", build=False,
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
    with ctx.suite.case("1.2", "从发布包非交互安装中心（自签部署 CA + 启用签发，默认构建）"):
        proc = run_installer(
            ctx,
            "install-main",
            install_base_args(ctx, ctx.install_dir, issuance="on", build=True),
            timeout=1800,
        )
        if proc.returncode != 0:
            raise FatalError(f"安装失败: {ctx.fail_tail('install-main', proc, 40)}")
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
        expect_eq(state.get("CA_TRUST_INSTALLED"), "0", "主安装不应自动写系统信任")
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
        expect_eq(env.get("CONNECTOR_CERT_ALLOWED_DOMAINS", ""), "", "loopback 主机默认允许域名应为空")
        expect_eq(env.get("CONNECTOR_CERT_MAX_SANS", "8"), "8", "默认 max-sans")

    # 管理员登录/改密、创建数据源账户 alice
    with ctx.suite.case("1.8", "管理员初始密码登录→强制改密→重新登录；创建普通数据源账户 alice"):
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


# ---------------------------------------------------------------------------
# 阶段 2：连接器包 setup / serve / ingest / 检索 / ticket / 下载 / 停止
# ---------------------------------------------------------------------------
def run_wrapper(ctx: DeployCtx, label: str, args: list[str], *, timeout: float = 180) -> subprocess.CompletedProcess:
    must(ctx.wrapper is not None, "连接器入口未初始化")
    return ctx.run(label, [str(ctx.wrapper), *args], cwd=ctx.work, timeout=timeout)


def start_connector(ctx: DeployCtx, timeout: float = 60) -> None:
    must(ctx.wrapper is not None, "连接器入口未初始化")
    must(H.port_is_free(ctx.connector_port), f"连接器端口 {ctx.connector_port} 已被占用，无法启动 serve")
    ctx.connector_log_path.parent.mkdir(parents=True, exist_ok=True)
    ctx.connector_logf = open(ctx.connector_log_path, "wb")
    ctx.connector_proc = subprocess.Popen(
        [str(ctx.wrapper), "serve", "--config", str(ctx.connector_config)],
        cwd=str(ctx.work),
        env=ctx.docker_env(),
        stdout=ctx.connector_logf,
        stderr=subprocess.STDOUT,
        start_new_session=True,
    )
    ctx.connector_pid_path.write_text(str(ctx.connector_proc.pid), encoding="utf-8")
    deadline = time.time() + timeout
    last = "未开始"
    while time.time() < deadline:
        if ctx.connector_proc.poll() is not None:
            raise FatalError(f"连接器 serve 提前退出（rc={ctx.connector_proc.returncode}）：{redact_log_tail(ctx)}")
        if not H.port_is_free(ctx.connector_port):
            # 端口开始监听后，再等中心记录 online。
            while time.time() < deadline:
                if ctx.connector_proc.poll() is not None:
                    raise FatalError(f"连接器 serve 提前退出（rc={ctx.connector_proc.returncode}）：{redact_log_tail(ctx)}")
                detail = connector_detail(ctx)
                if detail is not None and detail.get("online") is True:
                    return
                last = f"online={detail.get('online') if detail else 'N/A'}"
                time.sleep(0.5)
            break
        time.sleep(0.3)
    raise FatalError(f"连接器未在 {timeout}s 内上线（{last}）：{redact_log_tail(ctx)}")


def redact_log_tail(ctx: DeployCtx, n: int = 20) -> str:
    try:
        if ctx.connector_logf is not None:
            ctx.connector_logf.flush()
        text = ctx.connector_log_path.read_text(encoding="utf-8", errors="replace")
        return ctx.redact(last_lines(text, n))
    except Exception:  # noqa: BLE001
        return "<无日志>"


def connector_detail(ctx: DeployCtx) -> dict | None:
    must(ctx.admin_client is not None, "管理员会话未建立")
    r = ctx.admin_client.call("POST", "/connectors/detail", query={"connector_id": ctx.connector_id})
    if r.status == 200 and isinstance(r.data, dict):
        return r.data
    return None


def phase_connector(ctx: DeployCtx) -> None:
    ca_path = ctx.ca_path
    ca_fp = ctx.ca_fp_main
    with ctx.suite.case("2.1", "连接器 Linux 包入口与 Windows 构建产物检查（不把 Windows 包当 Linux 包运行）"):
        must(ctx.wrapper is not None, "连接器入口未初始化")
        hp = run_wrapper(ctx, "connector:help", ["--help"])
        expect_eq(hp.returncode, 0, "连接器 --help 退出码")
        for word in ("setup", "serve", "ingest"):
            expect(word in (hp.stdout + hp.stderr), f"连接器 --help 未列出 {word}")
        vp = run_wrapper(ctx, "connector:version", ["--version"])
        expect_eq(vp.returncode, 0, "连接器 --version 退出码")
        expect((vp.stdout + vp.stderr).strip() != "", "连接器 --version 输出为空")
        sh = run_wrapper(ctx, "connector:setup-help", ["setup", "--help"])
        expect_eq(sh.returncode, 0, "连接器 setup --help 退出码")
        for token in ("--non-interactive", "--ca-fingerprint", "--new-password-file", "--pat-file", "serve --config"):
            expect(token in (sh.stdout + sh.stderr), f"setup --help 缺少 {token}")
        ctx.capture("connector:package-info", json.dumps({
            "linux_build": ctx.connector_build.get("commit"),
            "node": ctx.connector_build.get("node_version"),
            "windows": ctx.windows_info,
        }, ensure_ascii=False, indent=2))
        print(f"  Linux 包: {mask_path(ctx.connector_linux)}（{H.sha256_file(ctx.connector_linux)[:12]}…）", flush=True)
        print(f"  Windows 包: {mask_path(ctx.connector_windows)}（{ctx.windows_info['sha256'][:12]}…，仅结构检查，不在 Linux 运行）", flush=True)

    with ctx.suite.case("2.2", "错误路径：setup 使用错误 CA 指纹时拒绝、无副作用、诊断脱敏"):
        neg_dir = ctx.work / "connector-neg"
        wrong_fp = "0" * 64
        if wrong_fp == ca_fp:
            wrong_fp = "1" * 64
        proc = run_wrapper(
            ctx,
            "connector:setup-wrong-fingerprint",
            [
                "setup", "--non-interactive",
                "--install-dir", str(neg_dir),
                "--center-url", ctx.web_origin,
                "--ca-fingerprint", wrong_fp,
                "--username", "alice",
                "--password-file", str(ctx.secrets_dir / "alice-initial-password"),
                "--new-password-file", str(ctx.secrets_dir / "alice-new-password"),
                "--listen-host", "127.0.0.1", "--listen-port", str(ctx.connector_port),
                "--public-fetch-url", f"https://localhost:{ctx.connector_port}/v1/files/content",
            ],
            timeout=120,
        )
        out = (proc.stdout or "") + "\n" + (proc.stderr or "")
        expect(proc.returncode != 0, f"CA 指纹不符时 setup 应非零退出，实际 rc={proc.returncode}")
        expect("指纹" in out or "fingerprint" in out.lower(), "CA 指纹不符诊断应说明指纹问题")
        expect("不匹配" in out or "不一致" in out or "mismatch" in out.lower(), "CA 指纹不符诊断应说明不匹配")
        expect(not (neg_dir / "connector.json").exists(), "CA 指纹失败后不应写入 connector.json")
        expect(not (neg_dir / "secrets" / "pat.txt").exists(), "CA 指纹失败后不应写入 PAT 文件")
        # 禁止输出任何秘密/token/私钥
        hits = H.scan_text(out, {"passwords": [ctx.alice_initial_pw, ctx.alice_new_pw, ctx.admin_new_pw]}, H.PATTERNS_DEFAULT)
        expect(not hits, f"setup 失败诊断命中敏感内容: {sorted(hits)}")
        # 确认未创建连接器（alice 账户无连接器）
        rl = ctx.admin_client.call("POST", "/connectors/list")
        expect_status(rl, 200, label="admin connectors/list")
        expect_eq(rl.data, [], "CA 指纹失败不应在中心创建连接器")

    with ctx.suite.case("2.3", "Linux 包非交互 setup：从中心下载 CA 并核对指纹、alice 登录/强制改密、创建 PAT 与连接器、自动申请证书"):
        must(H.port_is_free(ctx.connector_port), "连接器端口在 setup 前被占用")
        proc = run_wrapper(
            ctx,
            "connector:setup",
            [
                "setup", "--non-interactive",
                "--install-dir", str(ctx.connector_dir),
                "--center-url", ctx.web_origin,
                "--ca-fingerprint", ca_fp,
                "--username", "alice",
                "--password-file", str(ctx.secrets_dir / "alice-initial-password"),
                "--new-password-file", str(ctx.secrets_dir / "alice-new-password"),
                "--pat-name", "deploy-e2e-alice",
                "--listen-host", "127.0.0.1", "--listen-port", str(ctx.connector_port),
                "--public-fetch-url", f"https://localhost:{ctx.connector_port}/v1/files/content",
                "--storage-dir", str(ctx.connector_dir / "storage"),
                "--heartbeat-interval-ms", "2000",
            ],
            timeout=240,
        )
        if proc.returncode != 0:
            raise FatalError(f"连接器 setup 失败: {ctx.fail_tail('connector:setup', proc, 30)}")
        out = (proc.stdout or "") + "\n" + (proc.stderr or "")
        expect("connector.json" in out, "setup 输出未给出 connector.json 位置")
        expect("serve" in out, "setup 输出未给出下一步 serve 提示")
        expect("pat.txt" in out, "setup 输出未给出 PAT 文件位置")
        # 配置与秘密文件权限
        for path, want in (
            (ctx.connector_config, 0o600),
            (ctx.connector_secrets, 0o700),
            (ctx.connector_secrets / "pat.txt", 0o600),
            (ctx.connector_secrets / "ca.crt", 0o600),
            (ctx.connector_secrets / "tls.crt", 0o600),
            (ctx.connector_secrets / "tls.key", 0o600),
            (ctx.connector_dir / "storage", 0o700),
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
        pat_text = (ctx.connector_secrets / "pat.txt").read_text(encoding="utf-8").strip()
        expect(pat_text.startswith("fspat_") and len(pat_text) >= 20, "secrets/pat.txt PAT 格式异常")
        expect("\n" not in pat_text and " " not in pat_text, "PAT 文件应为单行单 token")
        ctx.alice_pat = pat_text
        ctx.add_secret("pats", pat_text)
        # connector.json 字段与秘密边界
        expect_eq(cfg.get("center_url"), ctx.web_origin, "connector.json center_url")
        expect_eq(cfg.get("ca_cert_file"), str(ctx.connector_secrets / "ca.crt"), "connector.json ca_cert_file")
        expect_eq(cfg.get("listen_host"), "127.0.0.1", "connector.json listen_host")
        expect_eq(cfg.get("listen_port"), ctx.connector_port, "connector.json listen_port")
        expect_eq(cfg.get("public_fetch_url"), f"https://localhost:{ctx.connector_port}/v1/files/content", "connector.json public_fetch_url")
        expect_eq(cfg.get("local_api_url"), f"https://127.0.0.1:{ctx.connector_port}", "connector.json local_api_url")
        expect_eq(cfg.get("storage_dir"), str(ctx.connector_dir / "storage"), "connector.json storage_dir")
        expect_eq(cfg.get("allowed_origins"), [ctx.web_origin], "connector.json allowed_origins")
        expect_eq(cfg.get("heartbeat_interval_ms"), 2000, "connector.json heartbeat_interval_ms")
        expect(ctx.alice_initial_pw not in cfg_text and ctx.alice_new_pw not in cfg_text, "connector.json 不得包含密码")
        expect("fspat_" not in cfg_text, "connector.json 不得包含 PAT")
        expect("PRIVATE KEY" not in cfg_text, "connector.json 不得包含私钥")
        expect(ctx.raw_marker not in cfg_text, "connector.json 不得包含原文标记")
        # CA / TLS 证书校验
        expect_eq(H.cert_fingerprint(ctx.connector_ca), ca_fp, "setup 保存的 CA 指纹应与中心一致")
        expect(H.cert_valid_now(ctx.connector_secrets / "tls.crt"), "连接器 TLS 证书不在有效期内")
        expect(H.key_matches_cert(ctx.connector_secrets / "tls.crt", ctx.connector_secrets / "tls.key"), "连接器 TLS 证书与私钥不匹配")
        expect(not H.cert_is_ca(ctx.connector_secrets / "tls.crt"), "连接器 TLS 证书不应为 CA 证书")
        expect(H.cert_has_eku(ctx.connector_secrets / "tls.crt", "serverAuth"), "连接器 TLS 证书缺少 serverAuth EKU")
        ok, vout = H.verify_cert_chain(ctx.connector_ca, ctx.connector_secrets / "tls.crt", hostname="localhost", ip="127.0.0.1")
        expect(ok, f"连接器 TLS 证书链校验失败: {vout[:200]}")
        dns, ips = H.cert_san(ctx.connector_secrets / "tls.crt")
        expect("localhost" in dns, f"连接器证书 SAN 缺少 localhost: {sorted(dns)}")
        expect("127.0.0.1" in ips, f"连接器证书 SAN 缺少 127.0.0.1: {sorted(ips)}")
        expect(ctx.access_host not in dns and ctx.access_host not in ips, "连接器证书 SAN 不应包含中心访问身份")
        # 连接器归属 alice（数据源账户），且签发审计存在
        detail = connector_detail(ctx)
        expect(detail is not None, "管理员查询连接器详情失败")
        expect_eq((detail.get("owner") or {}).get("user_id"), ctx.alice_user_id, "连接器 owner 应为 alice")
        expect_eq(detail.get("connector_id"), cid, "连接器详情 connector_id")
        rq = ctx.admin_client.call(
            "POST", "/audit/query",
            query={"action": "connector.certificate_issue", "decision": "allow", "resource_type": "connector", "resource_id": cid, "page": 1, "page_size": 20},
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

    with ctx.suite.case("2.4", "serve 启动（包内入口）→ 中心显示 connector online，心跳字段一致"):
        start_connector(ctx, timeout=60)
        detail = connector_detail(ctx)
        expect(detail is not None, "连接器详情不可用")
        expect_eq(detail.get("online"), True, "连接器中心状态 online")
        expect_eq(detail.get("fetch_url"), f"https://localhost:{ctx.connector_port}/v1/files/content", "心跳 fetch_url")
        expect_eq(detail.get("software_version"), ctx.connector_build.get("version", "0.1.0"), "心跳 software_version")
        expect(bool(detail.get("last_seen_at")), "心跳 last_seen_at 缺失")

    with ctx.suite.case("2.5", "ingest 一个 L1 夹具：created；中心检索命中、详情可见且 owner=alice"):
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
                "summary": "部署验证 L1 夹具项目：用于验证中心安装器、连接器 setup、接入、检索与取数闭环。",
                "tags": ["部署验证", "夹具"],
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
        proc = run_wrapper(
            ctx,
            "connector:ingest",
            ["ingest", "--config", str(ctx.connector_config), "--request", str(req_path),
             "--pat-file", str(ctx.connector_secrets / "pat.txt")],
            timeout=180,
        )
        out = (proc.stdout or "") + "\n" + (proc.stderr or "")
        expect_eq(proc.returncode, 0, f"ingest 退出码（code={out[:120]}）")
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

    with ctx.suite.case("2.7", "停止 serve：进程退出、端口释放、日志已采集"):
        expect(ctx.connector_proc is not None, "serve 未启动")
        ctx.stop_connector(capture_log=True)
        deadline = time.time() + 8
        while time.time() < deadline and not H.port_is_free(ctx.connector_port):
            time.sleep(0.3)
        expect(H.port_is_free(ctx.connector_port), f"停止 serve 后端口 {ctx.connector_port} 仍被占用")
        expect(not ctx.connector_pid_path.exists(), "connector pid 文件未清理")


# ---------------------------------------------------------------------------
# 阶段 3：同目录重跑（禁用签发 + --no-build）与数据保留
# ---------------------------------------------------------------------------
def phase_rerun(ctx: DeployCtx) -> None:
    ca_path = ctx.ca_path
    ca_fp = ctx.ca_fp_main

    with ctx.suite.case("3.1", "同目录重跑安装器（--issuance off --no-build）：数据目录/管理员/项目/连接器保留、CA 不变"):
        expect(ctx.admin_client is not None, "管理员会话未建立")
        # 基线确认（重跑前）
        expect_eq(host_data_marker(ctx.install_dir), ctx.data_before, "重跑前数据目录标记")
        before_sha = H.sha256_file(ca_path)
        proc = run_installer(
            ctx,
            "install-rerun-off",
            install_base_args(ctx, ctx.install_dir, issuance="off", build=False),
            timeout=900,
        )
        if proc.returncode != 0:
            raise FatalError(f"同目录重跑（禁用签发）失败: {ctx.fail_tail('install-rerun-off', proc, 40)}")
        state = H.load_env_file(ctx.install_dir / "install.env")
        assert_state_identity(ctx, state, "重跑禁用签发")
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

    with ctx.suite.case("4.1", "切换组织 CA（org-ca + --issuance off + --no-build）：CA 切换、/ca、503、数据保留"):
        proc = run_installer(
            ctx,
            "install-org-ca",
            install_base_args(ctx, ctx.install_dir, issuance="off", tls_mode="org-ca", build=False,
                              extra=["--ca-cert", str(org_crt), "--ca-key", str(org_key)]),
            timeout=900,
        )
        if proc.returncode != 0:
            raise FatalError(f"组织 CA 安装/切换失败: {ctx.fail_tail('install-org-ca', proc, 40)}")
        state = H.load_env_file(ctx.install_dir / "install.env")
        assert_state_identity(ctx, state, "org-ca")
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
        if ctx.connector_config.is_file():
            ctx.capture("final:connector.json", ctx.connector_config.read_text(encoding="utf-8", errors="replace"), mode="connector_json")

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
            else:
                sm = secrets_map
                patterns = H.PATTERNS_DEFAULT
            counts = H.scan_text(text, sm, patterns)
            if counts:
                per_label[label] = counts
                for k, v in counts.items():
                    total[k] = total.get(k, 0) + v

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
            "secret_categories": {k: len(v) for k, v in sorted(secrets_map.items())},
            "patterns": sorted(H.TOKEN_PATTERNS.keys()),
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
            "TLS_MODE", "ISSUANCE_ENABLED", "CA_FINGERPRINT", "SOURCE_VERSION", "SOURCE_COMMIT",
        )},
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
          f"build_commit={art['connector_build_commit']} node={art['connector_node_version']}", flush=True)
    print(f"中心发布包 sha256={art['center_sha256']}", flush=True)
    if ctx.scan_result:
        print(f"敏感扫描: targets={ctx.scan_result.get('targets')} hits={ctx.scan_result.get('hits')}", flush=True)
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
