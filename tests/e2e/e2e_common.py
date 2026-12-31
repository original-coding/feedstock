"""feedstock 后端 E2E 公共工具：HTTP 客户端、Compose/连接器进程管理、规范化 hash、断言与脱敏。

仅使用 Python 3 标准库。配套脚本：
  - tests/e2e/backend.py   后端闭环 E2E 主体
  - tests/e2e/logscan.py   敏感日志扫描
"""
from __future__ import annotations

import base64
import hashlib
import http.client
import http.cookiejar
import json
import os
import re
import secrets
import signal
import ssl
import subprocess
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
from contextlib import contextmanager
from datetime import datetime, timezone

ROOT = os.path.abspath(os.path.join(os.path.dirname(__file__), "..", ".."))
TMP = os.path.join(ROOT, "tmp")
E2E_DIR = os.path.join(TMP, "e2e")
CERT_DIR = os.path.join(TMP, "certs")
ENV_FILE = os.path.join(TMP, "compose.env")
COMPOSE_FILE = os.path.join(ROOT, "docker", "compose.yaml")
CA_CERT = os.path.join(CERT_DIR, "ca.crt")

# 连接器 Go 两二进制（scripts/build-connector-binaries.sh 默认输出；可由环境变量覆盖）。
# 相对路径按仓库根解析，与 scripts/lib.sh 和 Web E2E 的定位规则一致。
# `feedstock-connector` 负责 serve/运维/全局 CLI；`feedstock-connector-agent` 负责宿主机
# guide/validate/ingest/download（仅 --work-root 选择实例）。
_CONNECTOR_BIN_DIR_RAW = os.environ.get("FEEDSTOCK_CONNECTOR_BIN_DIR") or os.path.join(TMP, "connector-binaries")
CONNECTOR_BIN_DIR = (
    _CONNECTOR_BIN_DIR_RAW if os.path.isabs(_CONNECTOR_BIN_DIR_RAW) else os.path.join(ROOT, _CONNECTOR_BIN_DIR_RAW)
)
CONNECTOR_SERVE_BIN = os.path.join(CONNECTOR_BIN_DIR, "feedstock-connector")
CONNECTOR_AGENT_BIN = os.path.join(CONNECTOR_BIN_DIR, "feedstock-connector-agent")
# 两二进制模型下已退役的旧 agent 工具（不得再构建/安装/调用；升级卸载仅清理残留）。
OLD_CONNECTOR_BINS = ("feedstock-connector-download", "feedstock-connector-ingest")
# agent 可见输出（agent CLI / MCP 本地工具）不得出现的自身凭据/配置/旧命令内容；
# 业务凭据治理提示（只提示类别、不回显匹配内容）不在此列。
AGENT_OWN_FORBIDDEN_RE = re.compile(
    r"secrets/pat\.txt|connector\.json|install\.env|FEEDSTOCK_PAT|--pat-file|"
    r"(?:^|[\s\"'=])--pat(?:\s|=)|(?:^|[\s\"'=])--config(?:\s|=)|(?:^|[\s\"'=])--home(?:\s|=)|"
    r"ca trust|ca_cert_file|tls\.key|feedstock-connector-(?:download|ingest)|"
    r"(?<![A-Za-z])PAT(?![A-Za-z])|(?<![A-Za-z])CA(?![A-Za-z])"
)

# ---------------------------------------------------------------------------
# 秘密登记与脱敏（只用于防止诊断输出泄露；绝不打印秘密值）
# ---------------------------------------------------------------------------
_SECRETS: dict[str, set[str]] = {}


def register_secret(category: str, value: str | None) -> None:
    if not value or not isinstance(value, str):
        return
    _SECRETS.setdefault(category, set()).add(value)


def registered_secrets() -> dict[str, list[str]]:
    return {k: sorted(v) for k, v in _SECRETS.items() if v}


def redact_secrets(text: str) -> str:
    """把已登记的秘密值替换为 <redacted>，避免失败信息泄露。"""
    if not text:
        return text
    out = str(text)
    vals = sorted({v for vs in _SECRETS.values() for v in vs if len(v) >= 6}, key=len, reverse=True)
    for v in vals:
        if v in out:
            out = out.replace(v, "<redacted>")
    return out


# ---------------------------------------------------------------------------
# Agent CLI 工作根夹具（未安装/直跑 serve 测试用：connector.json + secrets/pat.txt）
# ---------------------------------------------------------------------------
def _atomic_write_private(path: str, data: str, mode: int) -> None:
    os.makedirs(os.path.dirname(path), exist_ok=True)
    tmp = path + f".tmp.{os.getpid()}"
    with open(tmp, "w", encoding="utf-8") as f:
        f.write(data)
    os.chmod(tmp, mode)
    os.replace(tmp, path)


def prepare_work_root(
    root: str,
    *,
    config: dict | None = None,
    config_path: str | None = None,
    pat: str | None = None,
    root_mode: int = 0o700,
) -> dict:
    """准备 agent CLI 工作根夹具：`<root>/connector.json`（0600）+ `<root>/secrets/pat.txt`（0600，目录 0700）。

    - `config`：连接器配置对象；写入 `config_path`（默认 `<root>/connector.json`）。配置中的
      `ca_cert_file`/`tls_cert_file`/`tls_key_file`/`storage_dir` 应为宿主侧真实路径（或容器 `/data`
      视图，由 agent CLI 映射到工作根）；相对 `ca_cert_file` 由 agent CLI 按工作根解析。
    - `pat`：当前实例 PAT；写入 `<root>/secrets/pat.txt`（单行、0600）。
    - `config_path`：配置文件可放在工作根外（如 raw serve 的 `--config` 路径），但该路径必须可被
      agent CLI 通过 `<root>/connector.json` 读取；调用方需保证二者一致。
    返回 `{"root", "config", "pat"}`，不记录/打印凭据。
    """
    root = os.path.abspath(root)
    os.makedirs(root, exist_ok=True)
    try:
        os.chmod(root, root_mode)
    except OSError:
        pass
    cfg_file = os.path.abspath(config_path) if config_path else os.path.join(root, "connector.json")
    if config is not None:
        _atomic_write_private(cfg_file, json.dumps(config, ensure_ascii=False, indent=2) + "\n", 0o600)
    secrets_dir = os.path.join(root, "secrets")
    os.makedirs(secrets_dir, exist_ok=True)
    os.chmod(secrets_dir, 0o700)
    pat_file = os.path.join(secrets_dir, "pat.txt")
    if pat is not None:
        write_work_root_pat(root, pat)
    return {"root": root, "config": cfg_file, "pat": pat_file}


def write_work_root_pat(root: str, pat: str) -> str:
    """写入/替换工作根 PAT 文件（单行 token，0600；目录 0700）；不返回、不打印凭据。"""
    secrets_dir = os.path.join(os.path.abspath(root), "secrets")
    os.makedirs(secrets_dir, exist_ok=True)
    os.chmod(secrets_dir, 0o700)
    pat_file = os.path.join(secrets_dir, "pat.txt")
    _atomic_write_private(pat_file, pat.strip() + "\n", 0o600)
    return pat_file


# ---------------------------------------------------------------------------
# 时间/哈希/规范化
# ---------------------------------------------------------------------------
def now_utc() -> datetime:
    return datetime.now(timezone.utc)


def iso(dt: datetime) -> str:
    return dt.astimezone(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


def parse_iso(s: str) -> datetime:
    s = s.strip()
    if s.endswith("Z"):
        s = s[:-1] + "+00:00"
    return datetime.fromisoformat(s).astimezone(timezone.utc)


def sha256_hex(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def b64url(data: bytes) -> str:
    return base64.urlsafe_b64encode(data).rstrip(b"=").decode("ascii")


def pkce_pair() -> tuple[str, str]:
    verifier = b64url(secrets.token_bytes(48))
    challenge = b64url(hashlib.sha256(verifier.encode("ascii")).digest())
    return verifier, challenge


def canonical_snapshot_hash(project: dict, files: list[dict]) -> str:
    """按 spec/canonicalization.md 计算 sha256-jcs-v1 快照 hash。

    project: {name, summary, tags}; files: [{path, content_hash, summary, classification}]。
    JCS：对象键按 UTF-16 码元排序（本实现键均为 ASCII，sort_keys 等价）；数组按规范排序；
    紧凑 JSON、UTF-8、不转义非 ASCII 字符。
    """
    p = {
        "name": project["name"],
        "summary": project["summary"],
        "tags": sorted(project["tags"], key=lambda t: t.encode("utf-8")),
    }
    fs = []
    for f in files:
        fs.append(
            {
                "path": f["path"],
                "content_hash": f["content_hash"],
                "summary": f["summary"],
                "classification": f["classification"],
            }
        )
    fs.sort(key=lambda f: f["path"].encode("utf-8"))
    canonical = json.dumps({"project": p, "files": fs}, ensure_ascii=False, sort_keys=True, separators=(",", ":"))
    return sha256_hex(canonical.encode("utf-8"))


def manifest(project: dict, files: list[dict]) -> dict:
    """构造提交中心/连接器的完整快照清单（snapshot-manifest.json 形状）。"""
    return {
        "schema_version": "1",
        "snapshot_hash_algorithm": "sha256-jcs-v1",
        "snapshot_hash": canonical_snapshot_hash(project, files),
        "project": {
            "name": project["name"],
            "summary": project["summary"],
            "tags": list(project["tags"]),
        },
        "files": [
            {
                "path": f["path"],
                "content_hash": f["content_hash"],
                "summary": f["summary"],
                "classification": f["classification"],
            }
            for f in files
        ],
    }


# ---------------------------------------------------------------------------
# HTTP
# ---------------------------------------------------------------------------
class NetworkError(RuntimeError):
    pass


class Res:
    def __init__(self, status: int, headers=None, raw: bytes = b"", url: str = ""):
        self.status = status
        self.headers = headers if headers is not None else {}
        self.raw = raw
        self.url = url
        self.text = raw.decode("utf-8", "replace") if raw else ""
        self.data = None
        ct = ""
        try:
            ct = self.headers.get("Content-Type", "") or ""
        except Exception:  # noqa: BLE001
            ct = ""
        if self.text and ("json" in ct or self.text.lstrip().startswith(("{", "["))):
            try:
                self.data = json.loads(self.text)
            except Exception:  # noqa: BLE001
                self.data = None

    @property
    def code(self):
        if isinstance(self.data, dict):
            return self.data.get("code")
        return None

    @property
    def request_id(self):
        if isinstance(self.data, dict):
            return self.data.get("request_id")
        return self.headers.get("X-Request-Id") if self.headers else None

    def __repr__(self) -> str:  # 诊断用：不包含响应体
        return f"<Res status={self.status} code={self.code} request_id={self.request_id}>"


class _NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):  # noqa: D401
        return None


def http_request(
    url: str,
    method: str = "GET",
    headers: dict | None = None,
    body: bytes | None = None,
    timeout: float = 60,
    ca: str | None = CA_CERT,
    follow: bool = True,
) -> Res:
    h = {"Accept": "application/json"}
    if headers:
        h.update(headers)
    ctx = ssl.create_default_context(cafile=ca) if ca else ssl._create_unverified_context()  # noqa: SLF001
    handlers: list = [urllib.request.HTTPSHandler(context=ctx)]
    if not follow:
        handlers.append(_NoRedirect())
    opener = urllib.request.build_opener(*handlers)
    req = urllib.request.Request(url, data=body, headers=h, method=method)
    try:
        with opener.open(req, timeout=timeout) as resp:
            raw = resp.read()
            return Res(resp.status, resp.headers, raw, url)
    except urllib.error.HTTPError as e:
        raw = e.read()
        return Res(e.code, e.headers, raw, url)
    except Exception as e:  # noqa: BLE001
        raise NetworkError(f"{method} {url} 失败: {type(e).__name__}: {str(e)[:200]}") from e


class Client:
    """中心 API 客户端：可选 cookie jar（网页会话 / refresh）与 Bearer（PAT / access token）。"""

    def __init__(self, base_url: str, origin: str, ca: str = CA_CERT, name: str = "client"):
        self.base = base_url.rstrip("/")
        self.origin = origin.rstrip("/")
        self.ca = ca
        self.name = name
        self.bearer: str | None = None
        self.cookiejar = http.cookiejar.CookieJar()
        ctx = ssl.create_default_context(cafile=ca)
        self._opener = urllib.request.build_opener(
            urllib.request.HTTPSHandler(context=ctx), urllib.request.HTTPCookieProcessor(self.cookiejar)
        )
        self._no_redirect = urllib.request.build_opener(
            urllib.request.HTTPSHandler(context=ctx),
            urllib.request.HTTPCookieProcessor(self.cookiejar),
            _NoRedirect(),
        )

    def set_bearer(self, token: str | None) -> None:
        self.bearer = token

    def cookie(self, name: str) -> str | None:
        for c in self.cookiejar:
            if c.name == name:
                return c.value
        return None

    def call(
        self,
        method: str,
        path: str,
        query=None,
        json_body=None,
        form=None,
        headers: dict | None = None,
        bearer="__default__",
        origin: bool = False,
        follow: bool = True,
        timeout: float = 60,
    ) -> Res:
        url = self.base + "/api/v1" + path
        if query:
            pairs = []
            if isinstance(query, dict):
                for k, v in query.items():
                    if v is None:
                        continue
                    if isinstance(v, (list, tuple)):
                        pairs.extend((k, str(x)) for x in v)
                    else:
                        pairs.append((k, str(v)))
            else:
                pairs = list(query)
            if pairs:
                url += "?" + urllib.parse.urlencode(pairs)
        h = {"Accept": "application/json"}
        if headers:
            h.update(headers)
        body = None
        if json_body is not None:
            body = json.dumps(json_body, ensure_ascii=False).encode("utf-8")
            h["Content-Type"] = "application/json"
        elif form is not None:
            body = urllib.parse.urlencode(form).encode("utf-8")
            h["Content-Type"] = "application/x-www-form-urlencoded"
        tok = self.bearer if bearer == "__default__" else bearer
        if tok:
            h["Authorization"] = "Bearer " + tok
        if origin:
            h["Origin"] = self.origin
        req = urllib.request.Request(url, data=body, headers=h, method=method)
        opener = self._opener if follow else self._no_redirect
        try:
            with opener.open(req, timeout=timeout) as resp:
                raw = resp.read()
                return Res(resp.status, resp.headers, raw, url)
        except urllib.error.HTTPError as e:
            raw = e.read()
            return Res(e.code, e.headers, raw, url)
        except Exception as e:  # noqa: BLE001
            raise NetworkError(f"{method} {path} 失败: {type(e).__name__}: {str(e)[:200]}") from e


# ---------------------------------------------------------------------------
# 断言与用例记录
# ---------------------------------------------------------------------------
class FatalError(RuntimeError):
    """结构性失败：无法继续执行后续用例。"""


class Suite:
    def __init__(self, fail_fast: bool = False):
        self.fail_fast = fail_fast
        self.cases: list[dict] = []
        self.failed: list[str] = []
        self.started = time.time()

    @contextmanager
    def case(self, ident: str, desc: str):
        t = time.time()
        try:
            yield
        except FatalError as e:
            ms = int((time.time() - t) * 1000)
            msg = redact_secrets(str(e))
            self.cases.append({"id": ident, "desc": desc, "ok": False, "ms": ms, "error": msg, "fatal": True})
            self.failed.append(ident)
            print(f"[FATAL] {ident} {desc} ({ms}ms): {msg}", flush=True)
            raise
        except Exception as e:  # noqa: BLE001
            ms = int((time.time() - t) * 1000)
            msg = redact_secrets(f"{type(e).__name__}: {e}")
            self.cases.append({"id": ident, "desc": desc, "ok": False, "ms": ms, "error": msg})
            self.failed.append(ident)
            print(f"[FAIL] {ident} {desc} ({ms}ms): {msg}", flush=True)
            if self.fail_fast:
                raise
        else:
            ms = int((time.time() - t) * 1000)
            self.cases.append({"id": ident, "desc": desc, "ok": True, "ms": ms})
            print(f"[PASS] {ident} {desc} ({ms}ms)", flush=True)

    @property
    def passed(self) -> int:
        return sum(1 for c in self.cases if c["ok"])

    @property
    def failed_count(self) -> int:
        return len(self.failed)

    @property
    def duration_s(self) -> float:
        return round(time.time() - self.started, 1)


def expect(cond: bool, msg: str) -> None:
    if not cond:
        raise AssertionError(msg)


def expect_eq(actual, expected, label: str = "") -> None:
    if actual != expected:
        raise AssertionError(f"{label}: 期望 {expected!r}，实际 {actual!r}")


def expect_in(actual, allowed, label: str = "") -> None:
    if actual not in allowed:
        raise AssertionError(f"{label}: 期望属于 {sorted(map(str, allowed))!r}，实际 {actual!r}")


def expect_status(res: Res, status: int | tuple[int, ...], code: str | None = None, label: str = "") -> Res:
    statuses = (status,) if isinstance(status, int) else status
    if res.status not in statuses or (code is not None and res.code != code):
        prefix = f"{label}: " if label else ""
        want_code = f" code={code}" if code else ""
        raise AssertionError(
            f"{prefix}期望 HTTP {'/'.join(map(str, statuses))}{want_code}，实际 HTTP {res.status} code={res.code} request_id={res.request_id}"
        )
    return res


def expect_problem(res: Res, status: int | tuple[int, ...], code: str | tuple[str, ...], label: str = "") -> Res:
    codes = (code,) if isinstance(code, str) else tuple(code)
    statuses = (status,) if isinstance(status, int) else status
    if res.status not in statuses:
        raise AssertionError(
            f"{label}: 期望 HTTP {'/'.join(map(str, statuses))} code∈{codes}，实际 HTTP {res.status} code={res.code} request_id={res.request_id}"
        )
    if res.code not in codes:
        raise AssertionError(
            f"{label}: 期望错误码 {codes}，实际 HTTP {res.status} code={res.code} request_id={res.request_id}"
        )
    # problem+json 基本字段（errors.md）
    if isinstance(res.data, dict):
        expect(res.data.get("status") == res.status, f"{label}: problem.status={res.data.get('status')} 与 HTTP {res.status} 不一致")
        expect(bool(res.data.get("type")), f"{label}: problem 缺少 type")
        expect(bool(res.data.get("title")), f"{label}: problem 缺少 title")
        expect(bool(res.data.get("request_id")), f"{label}: problem 缺少 request_id")
    return res


def expect_field(obj: dict, field: str, label: str = "") -> object:
    expect(isinstance(obj, dict) and field in obj, f"{label}: 缺少字段 {field}")
    return obj[field]


# ---------------------------------------------------------------------------
# 环境文件 / Compose / 健康检查
# ---------------------------------------------------------------------------
def docker_env() -> dict:
    env = os.environ.copy()
    if not env.get("DOCKER_CONFIG"):
        home = os.path.expanduser("~")
        d = os.path.join(home, ".docker")
        if not os.path.isdir(d) or not os.access(d, os.W_OK):
            cfg = os.path.join(TMP, "docker-config")
            os.makedirs(cfg, exist_ok=True)
            env["DOCKER_CONFIG"] = cfg
    return env


def env_file_get(key: str, default: str = "", path: str = ENV_FILE) -> str:
    if not os.path.isfile(path):
        return default
    with open(path, "r", encoding="utf-8") as f:
        for line in f:
            line = line.rstrip("\n")
            if line.startswith(key + "="):
                return line[len(key) + 1 :]
    return default


def env_file_set(key: str, value: str, path: str = ENV_FILE) -> None:
    lines: list[str] = []
    if os.path.isfile(path):
        with open(path, "r", encoding="utf-8") as f:
            for line in f:
                if line.startswith(key + "="):
                    continue
                lines.append(line)
    lines.append(f"{key}={value}\n")
    tmp = path + f".tmp.{os.getpid()}"
    with open(tmp, "w", encoding="utf-8") as f:
        f.writelines(lines)
    os.chmod(tmp, 0o600)
    os.replace(tmp, path)


class Stack:
    """Compose 栈控制（center 重启、时钟偏移、健康检查）。"""

    def __init__(self, base_url: str, origin: str):
        self.base_url = base_url.rstrip("/")
        self.origin = origin
        self.env_file = ENV_FILE
        self.compose_file = COMPOSE_FILE

    def compose(self, *args: str, timeout: float = 600, check: bool = True) -> subprocess.CompletedProcess:
        cmd = [
            "docker",
            "compose",
            "--env-file",
            self.env_file,
            "-f",
            self.compose_file,
            *args,
        ]
        proc = subprocess.run(cmd, cwd=ROOT, env=docker_env(), capture_output=True, text=True, timeout=timeout)
        if check and proc.returncode != 0:
            tail = (proc.stderr or proc.stdout or "").strip()[-400:]
            raise FatalError(f"compose {' '.join(args)} 失败: {redact_secrets(tail)}")
        return proc

    def health(self, timeout: float = 120) -> bool:
        deadline = time.time() + timeout
        last = ""
        while time.time() < deadline:
            try:
                r = http_request(self.base_url + "/api/v1/health", timeout=3)
                if r.status == 200 and isinstance(r.data, dict) and r.data.get("status") == "ok":
                    return True
                last = f"HTTP {r.status} {r.code}"
            except Exception as e:  # noqa: BLE001
                last = type(e).__name__
            time.sleep(1)
        print(f"  (health 等待超时: {last})", file=sys.stderr)
        return False

    def wait_health(self, timeout: float = 120) -> None:
        if not self.health(timeout):
            raise FatalError(f"中心未在 {timeout}s 内健康")

    def stop_center(self) -> None:
        self.compose("stop", "center")
        time.sleep(0.5)

    def start_center(self, timeout: float = 120) -> None:
        self.compose("start", "center")
        self.wait_health(timeout)

    def set_clock_offset(self, offset: str, timeout: float = 150) -> None:
        """修改 compose.env 的 CLOCK_OFFSET 并重建 center（保留 db/embedding 数据）。"""
        env_file_set("CLOCK_OFFSET", offset, self.env_file)
        self.compose("up", "-d", "--no-build", "--no-deps", "--force-recreate", "center", timeout=180)
        self.wait_health(timeout)

    def current_clock_offset(self) -> str:
        return env_file_get("CLOCK_OFFSET", "0s", self.env_file)

    def compose_logs(self) -> str:
        proc = self.compose("logs", "--no-color", timeout=180, check=False)
        return (proc.stdout or "") + (proc.stderr or "")


# ---------------------------------------------------------------------------
# 连接器进程
# ---------------------------------------------------------------------------
def _pid_is_connector(pid: int, config_path: str) -> bool:
    """确认 pid 确为以 --config <config_path> 运行的本连接器 Go 进程，避免误杀复用 pid。"""
    try:
        with open(f"/proc/{pid}/cmdline", "rb") as f:
            argv = [a.decode("utf-8", "replace") for a in f.read().split(b"\0") if a]
    except OSError:
        return False
    if len(argv) < 2 or os.path.basename(argv[0]) not in ("feedstock-connector", "feedstock-connector.exe"):
        return False
    # E2E 以 `serve --config <path>` 启动；要求 argv[1] 就是 serve，避免把其他参数值误认成命令。
    if argv[1] != "serve":
        return False
    cfg = ""
    prev = ""
    for arg in argv[2:]:
        if prev == "--config":
            cfg = arg
        if arg.startswith("--config="):
            cfg = arg[len("--config=") :]
        prev = arg
    if not cfg:
        return False
    if not os.path.isabs(cfg):
        try:
            cwd = os.readlink(f"/proc/{pid}/cwd")
        except OSError:
            return False
        cfg = os.path.join(cwd, cfg)
    try:
        return os.path.realpath(cfg) == os.path.realpath(config_path)
    except OSError:
        return False


class ConnectorProc:
    def __init__(self, config_path: str, log_path: str, pid_path: str | None = None):
        self.config_path = config_path
        self.log_path = log_path
        self.pid_path = pid_path or os.path.join(E2E_DIR, "connector.pid")
        self.proc: subprocess.Popen | None = None
        self._logf = None

    def pid(self) -> int | None:
        if self.proc is not None and self.proc.poll() is None:
            return self.proc.pid
        try:
            with open(self.pid_path, "r", encoding="utf-8") as f:
                pid = int(f.read().strip())
            if pid > 0:
                os.kill(pid, 0)
                # pid 文件可能来自残留运行；只有确认仍是本连接器进程才返回。
                if _pid_is_connector(pid, self.config_path):
                    return pid
        except Exception:  # noqa: BLE001
            return None
        return None

    def stop(self) -> None:
        pid = self.pid()
        if pid is not None:
            try:
                os.killpg(os.getpgid(pid), signal.SIGTERM)
            except Exception:  # noqa: BLE001
                try:
                    os.kill(pid, signal.SIGTERM)
                except Exception:  # noqa: BLE001
                    pass
            deadline = time.time() + 8
            while time.time() < deadline:
                if self.proc is not None and self.proc.poll() is not None:
                    break
                try:
                    os.kill(pid, 0)
                except OSError:
                    break
                time.sleep(0.2)
            else:
                try:
                    os.killpg(os.getpgid(pid), signal.SIGKILL)
                except Exception:  # noqa: BLE001
                    try:
                        os.kill(pid, signal.SIGKILL)
                    except Exception:  # noqa: BLE001
                        pass
            time.sleep(0.5)
        if self.proc is not None:
            try:
                self.proc.wait(timeout=5)
            except Exception:  # noqa: BLE001
                pass
        self.proc = None
        try:
            os.remove(self.pid_path)
        except OSError:
            pass
        if self._logf is not None:
            try:
                self._logf.close()
            except Exception:  # noqa: BLE001
                pass
            self._logf = None

    def start(self, timeout: float = 20) -> None:
        self.stop()
        server = CONNECTOR_SERVE_BIN
        if not os.path.isfile(server) or not os.access(server, os.X_OK):
            raise FatalError(
                f"未找到连接器 Go 主二进制 {server}；请先运行 bash scripts/build-connector-binaries.sh（scripts/e2e-backend.sh 会自动构建）"
            )
        os.makedirs(os.path.dirname(self.log_path), exist_ok=True)
        self._logf = open(self.log_path, "a", encoding="utf-8")
        self.proc = subprocess.Popen(
            [server, "serve", "--config", self.config_path],
            cwd=ROOT,
            stdout=self._logf,
            stderr=subprocess.STDOUT,
            start_new_session=True,
        )
        with open(self.pid_path, "w", encoding="utf-8") as f:
            f.write(str(self.proc.pid))
        # 等待连接器 HTTPS 端口可用（TLS 校验）。
        deadline = time.time() + timeout
        ctx = ssl.create_default_context(cafile=CA_CERT)
        while time.time() < deadline:
            if self.proc.poll() is not None:
                self.stop()
                raise FatalError("连接器进程提前退出（详见 tmp/e2e/connector.log）")
            try:
                conn = http.client.HTTPSConnection("localhost", 9443, context=ctx, timeout=1)
                conn.request("GET", "/")
                conn.getresponse().read()
                conn.close()
                return
            except Exception:  # noqa: BLE001
                time.sleep(0.3)
        self.stop()
        raise FatalError("连接器未在 20s 内开始监听 9443")


# ---------------------------------------------------------------------------
# 连接器/中心原始 HTTPS 请求（连接器不走 /api/v1 前缀）
# ---------------------------------------------------------------------------
def connector_http(
    method: str,
    path: str,
    query=None,
    headers: dict | None = None,
    body: bytes | None = None,
    host: str = "localhost",
    port: int = 9443,
    timeout: float = 60,
) -> Res:
    target = path
    if query:
        pairs = []
        if isinstance(query, dict):
            for k, v in query.items():
                if v is not None:
                    pairs.append((k, str(v)))
        else:
            pairs = list(query)
        if pairs:
            target += "?" + urllib.parse.urlencode(pairs)
    url = f"https://{host}:{port}{target}"
    ctx = ssl.create_default_context(cafile=CA_CERT)
    conn = http.client.HTTPSConnection(host, port, context=ctx, timeout=timeout)
    h = {"Accept": "application/json"}
    if headers:
        h.update(headers)
    if body is not None and "Content-Type" not in h:
        h["Content-Type"] = "application/json"
    try:
        conn.request(method, target, body=body, headers=h)
        resp = conn.getresponse()
        raw = resp.read()
        hdrs = dict(resp.getheaders())
        return Res(resp.status, hdrs, raw, url)
    finally:
        conn.close()


def connector_download(ticket: str, file_id: str, host: str = "localhost", port: int = 9443, origin: str | None = None, timeout: float = 60) -> Res:
    """直连连接器取数：POST /v1/files/content?file_id=...，Authorization: Bearer <ticket>。"""
    ctx = ssl.create_default_context(cafile=CA_CERT)
    conn = http.client.HTTPSConnection(host, port, context=ctx, timeout=timeout)
    q = urllib.parse.urlencode({"file_id": file_id})
    h = {"Authorization": "Bearer " + ticket, "Content-Length": "0"}
    if origin:
        h["Origin"] = origin
    try:
        conn.request("POST", "/v1/files/content?" + q, headers=h)
        resp = conn.getresponse()
        raw = resp.read()
        hdrs = dict(resp.getheaders())
        return Res(resp.status, hdrs, raw, f"https://{host}:{port}/v1/files/content")
    finally:
        conn.close()


def connector_problem(res: Res) -> Res:
    """校验连接器错误为 problem+json（含 code/request_id）。"""
    if res.status >= 400:
        expect(isinstance(res.data, dict), f"连接器错误响应不是 JSON（HTTP {res.status}）")
        expect(bool(res.data.get("code")), f"连接器错误缺少 code（HTTP {res.status}）")
        expect(bool(res.data.get("request_id")), f"连接器错误缺少 request_id（HTTP {res.status}）")
    return res


# ---------------------------------------------------------------------------
# 自检（离线可运行）：固定快照向量、PKCE、脱敏、时间解析
# ---------------------------------------------------------------------------
def self_test() -> int:
    ok = True

    def check(cond: bool, msg: str) -> None:
        nonlocal ok
        if cond:
            print(f"[PASS] self-test: {msg}")
        else:
            ok = False
            print(f"[FAIL] self-test: {msg}")

    fixture = os.path.join(ROOT, "spec", "fixtures", "snapshot-hash-v1.json")
    if os.path.isfile(fixture):
        with open(fixture, "r", encoding="utf-8") as f:
            data = json.load(f)
        for vec in data["vectors"]:
            got = canonical_snapshot_hash(vec["input"]["project"], vec["input"]["files"])
            check(got == vec["snapshot_hash"], f"快照向量 {vec['id']} hash 一致")
    else:
        check(False, "spec/fixtures/snapshot-hash-v1.json 存在")

    v, c = pkce_pair()
    check(len(v) >= 43 and len(c) == 43, "PKCE verifier/challenge 长度合法")
    check(c == b64url(hashlib.sha256(v.encode("ascii")).digest()), "PKCE S256 challenge 可复算")

    register_secret("passwords", "VerySecretPass123")
    red = redact_secrets("oops VerySecretPass123 leaked")
    check("VerySecretPass123" not in red and "<redacted>" in red, "脱敏替换生效")

    check(parse_iso("2026-12-15T03:00:00Z").tzinfo is not None, "RFC3339 解析")

    # 脚本语法/可执行性等静态检查不在此处；由 scripts 负责。
    return 0 if ok else 1


if __name__ == "__main__":
    if len(sys.argv) > 1 and sys.argv[1] == "--self-test":
        sys.exit(self_test())
    print(__doc__)
