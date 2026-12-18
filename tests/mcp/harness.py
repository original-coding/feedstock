"""tests/mcp 公共测试工具：测试 PKI、fake 中心/连接器、MCP stdio/HTTP 进程驱动、
JSON Schema 子集校验、契约加载与敏感信息扫描。

只使用 Python 3 标准库与仓库已依赖的 `openssl` 命令；不引入新运行时依赖。
本模块不访问真实中心/连接器、不读写仓库数据卷，所有临时文件都放在测试临时目录。
"""
from __future__ import annotations

import hashlib
import http.client
import json
import os
import queue
import re
import signal
import socket
import ssl
import subprocess
import tempfile
import threading
import time
from dataclasses import dataclass, field
from datetime import datetime, timezone
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from typing import Any, Callable, Iterable
from urllib.parse import parse_qsl, urlsplit

ROOT = Path(__file__).resolve().parents[2]
SPEC_MCP = ROOT / "spec" / "mcp"
DEFAULT_BINARY = Path(os.environ.get("MCP_BIN") or (ROOT / "tmp" / "feedstock-mcp"))

# ---------------------------------------------------------------------------
# 固定测试数据（合成；不含真实凭据或业务数据）
# ---------------------------------------------------------------------------
USER_ID = "2a3b4c5d-6e7f-4809-9a1b-2c3d4e5f6a7b"
OTHER_USER_ID = "3b4c5d6e-7f80-491a-8b2c-3d4e5f6a7b8c"
PROJECT_ID = "0b6f3c2e-5f0a-4d1e-9a77-2c8f1d4b6e01"
OTHER_PROJECT_ID = "1c7a4d3f-6a1b-4e2f-8b88-3d9e2e5c7f02"
FILE_ID = "9c8b7a65-4321-4fed-8cba-0123456789ab"
OTHER_FILE_ID = "8b7a6954-3210-4edc-9ba0-123456789abc"
CONNECTOR_ID = "6a1d2c3b-4e5f-4a6b-8c7d-9e0f1a2b3c4d"
OWNER_ID = "1f2e3d4c-5b6a-4798-8a9b-0c1d2e3f4a5b"
GRANT_ID = "4d3c2b1a-0f9e-4d8c-9b7a-6f5e4d3c2b1a"
REQUEST_ID = "3c1a9d2e-7b4f-4c8a-9e1d-2f3a4b5c6d7e"
UPDATED_AT = "2026-12-18T08:30:00Z"
EXPIRES_AT = "2026-12-25T08:30:00Z"

TEST_PAT = "test-pat-0123456789abcdef0123456789abcdef"
TEST_TICKET = "fst_testticket0123456789abcdefghijklmnopqrstuv"
RAW_MARKER = "RAW-MARKER-4f3c2b1a-未授权原文不得入库"
DEFAULT_CONTENT = (
    "# 年度报告\n\n"
    f"{RAW_MARKER}\n\n"
    "本文件仅用于 feedstock MCP 黑盒测试的合成内容，不含真实业务数据。\n"
).encode("utf-8")
DEFAULT_HASH = hashlib.sha256(DEFAULT_CONTENT).hexdigest()
EMPTY_SHA256 = hashlib.sha256(b"").hexdigest()


def sha256_hex(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def utc_now() -> str:
    return datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


# ---------------------------------------------------------------------------
# 秘密登记、脱敏与扫描（只输出类别/数量，不输出秘密值）
# ---------------------------------------------------------------------------
_SECRETS: dict[str, set[str]] = {}
_SECRETS_LOCK = threading.Lock()

SECRET_PATTERNS: dict[str, re.Pattern[str]] = {
    "pattern:fspat": re.compile(r"fspat_[A-Za-z0-9_-]{16,}"),
    "pattern:fsc": re.compile(r"fsc_[A-Za-z0-9_-]{16,}"),
    "pattern:fst": re.compile(r"fst_[A-Za-z0-9_-]{16,}"),
    "pattern:fsr": re.compile(r"fsr_[A-Za-z0-9_-]{16,}"),
    "pattern:fss": re.compile(r"fss_[A-Za-z0-9_-]{16,}"),
    "pattern:jwt": re.compile(r"eyJ[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]{4,}"),
    "pattern:bearer": re.compile(r"Bearer\s+[A-Za-z0-9._~+/=-]{20,}", re.IGNORECASE),
}


def register_secret(category: str, value: str | None) -> None:
    if not value or not isinstance(value, str) or len(value) < 6:
        return
    with _SECRETS_LOCK:
        _SECRETS.setdefault(category, set()).add(value)


def clear_secrets() -> None:
    with _SECRETS_LOCK:
        _SECRETS.clear()


def registered_secrets() -> dict[str, list[str]]:
    with _SECRETS_LOCK:
        return {k: sorted(v) for k, v in _SECRETS.items() if v}


def redact_secrets(text: str) -> str:
    """把已登记秘密值替换为 <redacted>，避免失败信息泄露。"""
    if not text:
        return text
    out = str(text)
    vals = sorted({v for vs in registered_secrets().values() for v in vs if len(v) >= 6}, key=len, reverse=True)
    for v in vals:
        if v in out:
            out = out.replace(v, "<redacted>")
    return out


def scan_text(text: str) -> dict[str, int]:
    """扫描文本中的已知秘密与兜底模式，返回类别 -> 命中次数（不返回值）。"""
    counts: dict[str, int] = {}
    for cat, values in registered_secrets().items():
        n = sum(text.count(v) for v in values)
        if n:
            counts[cat] = counts.get(cat, 0) + n
    for cat, rx in SECRET_PATTERNS.items():
        n = len(rx.findall(text))
        if n:
            counts[cat] = counts.get(cat, 0) + n
    return counts


def assert_text_clean(testcase, text: str, label: str, allow: Iterable[str] = ()) -> None:
    """断言文本不含已登记秘密/兜底模式；allow 中的类别可豁免（如原始内容文件本身）。"""
    allowed = set(allow)
    counts = {k: v for k, v in scan_text(text).items() if k not in allowed}
    if counts:
        testcase.fail(f"{label} 命中敏感信息（仅类别/数量）: {counts}")


# ---------------------------------------------------------------------------
# 测试 PKI（openssl；临时目录）
# ---------------------------------------------------------------------------
def _run_openssl(args: list[str], cwd: Path) -> None:
    proc = subprocess.run(["openssl", *args], cwd=str(cwd), capture_output=True, text=True, timeout=60)
    if proc.returncode != 0:
        raise RuntimeError(f"openssl 失败（{args[0]}）: {redact_secrets(proc.stderr.strip()[:300])}")


class TestPKI:
    """临时 CA + server 证书（SAN: localhost / 127.0.0.1 / ::1），用于 fake 中心与连接器。"""

    def __init__(self, directory: Path):
        self.dir = Path(directory)
        self.dir.mkdir(parents=True, exist_ok=True)
        self.ca_key = self.dir / "ca.key"
        self.ca_cert = self.dir / "ca.crt"
        self.server_key = self.dir / "server.key"
        self.server_cert = self.dir / "server.crt"
        self._generate()

    def _generate(self) -> None:
        _run_openssl(
            [
                "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-sha256",
                "-keyout", str(self.ca_key), "-out", str(self.ca_cert),
                "-days", "2", "-subj", "/CN=feedstock-mcp-test-ca",
                "-addext", "basicConstraints=critical,CA:TRUE",
                "-addext", "keyUsage=critical,keyCertSign,cRLSign",
            ],
            self.dir,
        )
        csr = self.dir / "server.csr"
        ext = self.dir / "server.ext"
        ext.write_text(
            "basicConstraints=CA:FALSE\n"
            "keyUsage=digitalSignature,keyEncipherment\n"
            "extendedKeyUsage=serverAuth\n"
            "subjectAltName=DNS:localhost,IP:127.0.0.1,IP:::1\n",
            encoding="utf-8",
        )
        _run_openssl(
            [
                "req", "-newkey", "rsa:2048", "-nodes", "-sha256",
                "-keyout", str(self.server_key), "-out", str(csr),
                "-subj", "/CN=localhost",
            ],
            self.dir,
        )
        _run_openssl(
            [
                "x509", "-req", "-in", str(csr), "-CA", str(self.ca_cert),
                "-CAkey", str(self.ca_key), "-CAcreateserial", "-sha256",
                "-out", str(self.server_cert), "-days", "2", "-extfile", str(ext),
            ],
            self.dir,
        )


# ---------------------------------------------------------------------------
# HTTP 服务器基础设施（fake 中心/连接器）
# ---------------------------------------------------------------------------
@dataclass
class Reply:
    status: int = 200
    headers: list[tuple[str, str]] = field(default_factory=list)
    body: bytes = b""
    chunks: list[bytes] | None = None  # 非 None 时使用 Transfer-Encoding: chunked
    close: bool = False  # 写完响应后关闭连接（用于模拟截断/无 Content-Length）


def json_reply(status: int, obj: Any, headers: Iterable[tuple[str, str]] = ()) -> Reply:
    body = json.dumps(obj, ensure_ascii=False, separators=(",", ":")).encode("utf-8")
    return Reply(status, [("Content-Type", "application/json"), *headers], body)


def problem_reply(
    status: int,
    code: str,
    *,
    request_id: str | None = None,
    detail: str | None = None,
    title: str | None = None,
    headers: Iterable[tuple[str, str]] = (),
) -> Reply:
    rid = request_id or REQUEST_ID
    body = {
        "type": f"urn:feedstock:error:{code}",
        "title": title or code.replace("_", " ").title(),
        "status": status,
        "instance": rid,
        "code": code,
        "request_id": rid,
    }
    if detail:
        body["detail"] = detail
    return Reply(
        status,
        [("Content-Type", "application/problem+json"), *headers],
        json.dumps(body, ensure_ascii=False).encode("utf-8"),
    )


class RecordedRequest:
    def __init__(self, method: str, path: str, raw_query: str, headers: dict[str, list[str]], body: bytes):
        self.method = method
        self.path = path
        self.raw_query = raw_query
        self.query: list[tuple[str, str]] = parse_qsl(raw_query, keep_blank_values=True)
        self.headers = headers
        self.body = body

    def header(self, name: str, default: str | None = None) -> str | None:
        vals = self.headers.get(name.lower())
        return vals[0] if vals else default

    def headers_all(self, name: str) -> list[str]:
        return list(self.headers.get(name.lower(), []))

    def query_all(self, name: str) -> list[str]:
        return [v for k, v in self.query if k == name]

    def query_first(self, name: str, default: str | None = None) -> str | None:
        vals = self.query_all(name)
        return vals[0] if vals else default

    def query_map(self) -> dict[str, str]:
        out: dict[str, str] = {}
        for k, v in self.query:
            out[k] = v
        return out

    def json(self) -> Any:
        return json.loads(self.body.decode("utf-8")) if self.body else None


class _BaseHandler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    server_version = "feedstock-test"
    sys_version = ""

    def log_message(self, fmt: str, *args: Any) -> None:  # noqa: A003 - 静默；测试不依赖 stderr 日志
        return

    def _handle(self) -> None:
        owner: FakeServer = self.server.owner  # type: ignore[attr-defined]
        length = int(self.headers.get("Content-Length") or 0)
        body = self.rfile.read(length) if length else b""
        hdrs: dict[str, list[str]] = {}
        for k, v in self.headers.items():
            hdrs.setdefault(k.lower(), []).append(v)
        parsed = urlsplit(self.path)
        req = RecordedRequest(self.command, parsed.path, parsed.query, hdrs, body)
        owner.record(req)
        try:
            reply = owner.dispatch(req)
        except Exception as exc:  # noqa: BLE001 - fake 服务器内部错误不应泄露堆栈到协议端
            owner.errors.append(f"{type(exc).__name__}: {exc}")
            reply = problem_reply(500, "internal.error", detail="fake server error")
        owner.write_reply(self, req, reply)

    do_GET = _handle
    do_POST = _handle
    do_PUT = _handle
    do_DELETE = _handle
    do_PATCH = _handle
    do_OPTIONS = _handle


class _ThreadingHTTPServer(ThreadingHTTPServer):
    daemon_threads = True
    allow_reuse_address = True


class FakeServer:
    """HTTPS fake 服务器基类（记录请求 + 可编程响应）。"""

    def __init__(self, pki: TestPKI):
        self.pki = pki
        self.requests: list[RecordedRequest] = []
        self.errors: list[str] = []
        self._lock = threading.Lock()
        self._httpd = _ThreadingHTTPServer(("127.0.0.1", 0), _BaseHandler)
        ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        ctx.load_cert_chain(str(pki.server_cert), str(pki.server_key))
        self._httpd.socket = ctx.wrap_socket(self._httpd.socket, server_side=True)
        self._httpd.owner = self  # type: ignore[attr-defined]
        self.port = self._httpd.server_address[1]
        self._thread = threading.Thread(target=self._httpd.serve_forever, kwargs={"poll_interval": 0.05}, daemon=True)
        self._thread.start()

    @property
    def host(self) -> str:
        return "127.0.0.1"

    @property
    def origin(self) -> str:
        return f"https://{self.host}:{self.port}"

    def record(self, req: RecordedRequest) -> None:
        with self._lock:
            self.requests.append(req)

    def dispatch(self, req: RecordedRequest) -> Reply:  # pragma: no cover - 子类实现
        raise NotImplementedError

    def clear_requests(self) -> None:
        with self._lock:
            self.requests.clear()

    def requests_for(self, path: str) -> list[RecordedRequest]:
        with self._lock:
            return [r for r in self.requests if r.path == path]

    def wait_for_requests(self, path: str, count: int = 1, timeout: float = 5.0) -> list[RecordedRequest]:
        deadline = time.time() + timeout
        while time.time() < deadline:
            got = self.requests_for(path)
            if len(got) >= count:
                return got
            time.sleep(0.02)
        return self.requests_for(path)

    def write_reply(self, handler: BaseHTTPRequestHandler, req: RecordedRequest, reply: Reply) -> None:
        headers = list(reply.headers)
        names = {k.lower() for k, _ in headers}
        # 默认回显 X-Request-Id（真实中心/连接器会回显）；problem 默认 request_id 取请求头。
        if "x-request-id" not in names:
            rid = req.header("x-request-id")
            if rid:
                headers.append(("X-Request-Id", rid))
        if "cache-control" not in names:
            headers.append(("Cache-Control", "no-store"))
        body = reply.body
        if reply.chunks is not None:
            if "transfer-encoding" not in names:
                headers.append(("Transfer-Encoding", "chunked"))
            handler.send_response(reply.status)
            for k, v in headers:
                handler.send_header(k, v)
            handler.end_headers()
            try:
                for chunk in reply.chunks:
                    handler.wfile.write(f"{len(chunk):x}\r\n".encode("ascii") + chunk + b"\r\n")
                    handler.wfile.flush()
                handler.wfile.write(b"0\r\n\r\n")
                handler.wfile.flush()
            except (BrokenPipeError, ConnectionResetError):
                pass
            return
        if "content-length" not in names:
            headers.append(("Content-Length", str(len(body))))
        if reply.close:
            headers.append(("Connection", "close"))
            handler.close_connection = True
        handler.send_response(reply.status)
        for k, v in headers:
            handler.send_header(k, v)
        handler.end_headers()
        try:
            if body:
                handler.wfile.write(body)
                handler.wfile.flush()
        except (BrokenPipeError, ConnectionResetError):
            pass

    def close(self) -> None:
        try:
            self._httpd.shutdown()
        except Exception:  # noqa: BLE001
            pass
        try:
            self._httpd.server_close()
        except Exception:  # noqa: BLE001
            pass


class FakeCenter(FakeServer):
    """可编程 fake 中心：默认实现 /api/v1/auth/me，其余路由由测试注册。"""

    def __init__(self, pki: TestPKI, pat: str = TEST_PAT, user_id: str = USER_ID):
        super().__init__(pki)
        self.pat = pat
        self.user_id = user_id
        self.routes: dict[str, Callable[[RecordedRequest], Reply]] = {}
        self.routes["/api/v1/auth/me"] = self.default_auth_me

    @property
    def base_url(self) -> str:
        return self.origin

    def on(self, path: str, handler: Callable[[RecordedRequest], Reply]) -> None:
        self.routes[path] = handler

    def default_auth_me(self, req: RecordedRequest) -> Reply:
        auth = req.header("authorization", "") or ""
        if not auth:
            return problem_reply(401, "auth.login_required", request_id=req.header("x-request-id"))
        if not auth.lower().startswith("bearer "):
            return problem_reply(401, "auth.token_invalid", request_id=req.header("x-request-id"))
        token = auth[7:].strip()
        if token != self.pat:
            return problem_reply(401, "auth.token_invalid", request_id=req.header("x-request-id"))
        return json_reply(
            200,
            {
                "user_id": self.user_id,
                "username": "tester",
                "display_name": "测试用户",
                "enabled": True,
                "is_admin": False,
                "created_at": "2026-12-18T00:00:00Z",
            },
        )

    def dispatch(self, req: RecordedRequest) -> Reply:
        handler = self.routes.get(req.path)
        if handler is None:
            return problem_reply(404, "resource.not_found", request_id=req.header("x-request-id"))
        return handler(req)


class FakeConnector(FakeServer):
    """可编程 fake 连接器：默认按文件+ticket 返回 octet-stream，可覆盖以模拟失败。"""

    def __init__(self, pki: TestPKI, ticket: str = TEST_TICKET, file_id: str = FILE_ID):
        super().__init__(pki)
        self.ticket = ticket
        self.file_id = file_id
        self.content = DEFAULT_CONTENT
        self.content_hash = sha256_hex(DEFAULT_CONTENT)
        self.filename = "annual-report.md"
        self.reply_fn: Callable[[RecordedRequest], Reply] | None = None

    @property
    def fetch_url(self) -> str:
        return f"{self.origin}/v1/files/content"

    def set_file(self, content: bytes, filename: str | None = None, file_id: str | None = None) -> None:
        self.content = content
        self.content_hash = sha256_hex(content)
        if filename is not None:
            self.filename = filename
        if file_id is not None:
            self.file_id = file_id

    def default_reply(self, req: RecordedRequest) -> Reply:
        auth = req.header("authorization", "") or ""
        if auth != f"Bearer {self.ticket}":
            return problem_reply(401, "ticket.invalid", request_id=req.header("x-request-id"), detail="The ticket is invalid.")
        if req.query_first("file_id") != self.file_id:
            return problem_reply(404, "resource.not_found", request_id=req.header("x-request-id"))
        headers = [
            ("Content-Type", "application/octet-stream"),
            ("Content-Disposition", f'attachment; filename="{self.filename}"'),
            ("X-Feedstock-Content-Hash", self.content_hash),
        ]
        return Reply(200, headers, self.content)

    def dispatch(self, req: RecordedRequest) -> Reply:
        if self.reply_fn is not None:
            return self.reply_fn(req)
        return self.default_reply(req)


# ---------------------------------------------------------------------------
# HTTP 客户端（用于访问 MCP HTTP 服务与验证辅助）
# ---------------------------------------------------------------------------
@dataclass
class Resp:
    status: int
    headers: list[tuple[str, str]]
    raw: bytes

    @property
    def text(self) -> str:
        return self.raw.decode("utf-8", "replace")

    @property
    def data(self) -> Any:
        try:
            return json.loads(self.raw.decode("utf-8"))
        except Exception:  # noqa: BLE001
            return None

    def header(self, name: str, default: str | None = None) -> str | None:
        for k, v in self.headers:
            if k.lower() == name.lower():
                return v
        return default

    def headers_all(self, name: str) -> list[str]:
        return [v for k, v in self.headers if k.lower() == name.lower()]

    def header_names(self) -> set[str]:
        return {k.lower() for k, _ in self.headers}


def http_call(
    host: str,
    port: int,
    method: str,
    path: str,
    *,
    headers: Iterable[tuple[str, str]] | dict[str, str] | None = None,
    body: bytes | None = None,
    tls: bool = False,
    ca_file: Path | str | None = None,
    timeout: float = 15.0,
    chunked: bool = False,
) -> Resp:
    """发送单个 HTTP 请求并读取完整响应（精确控制头，不自动带认证/Origin）。"""
    header_list: list[tuple[str, str]] = list(headers.items()) if isinstance(headers, dict) else list(headers or [])
    if tls:
        ctx = ssl.create_default_context(cafile=str(ca_file)) if ca_file else ssl.create_default_context()
        conn: http.client.HTTPConnection = http.client.HTTPSConnection(host, port, context=ctx, timeout=timeout)
    else:
        conn = http.client.HTTPConnection(host, port, timeout=timeout)
    try:
        if chunked and body is not None:
            conn.putrequest(method, path)
            for k, v in header_list:
                conn.putheader(k, v)
            conn.putheader("Transfer-Encoding", "chunked")
            conn.endheaders()
            # 分块发送，避免一次写入超大 body。
            step = 64 * 1024
            for i in range(0, len(body), step):
                chunk = body[i : i + step]
                conn.send(f"{len(chunk):x}\r\n".encode("ascii") + chunk + b"\r\n")
            conn.send(b"0\r\n\r\n")
        else:
            conn.request(method, path, body=body, headers=dict(header_list))
        resp = conn.getresponse()
        raw = resp.read()
        return Resp(resp.status, list(resp.getheaders()), raw)
    finally:
        conn.close()


# ---------------------------------------------------------------------------
# MCP HTTP 服务进程
# ---------------------------------------------------------------------------
def free_port(host: str = "127.0.0.1") -> int:
    s = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    s.bind((host, 0))
    port = s.getsockname()[1]
    s.close()
    return port


def _clean_env(extra: dict[str, str] | None = None) -> dict[str, str]:
    env = {k: v for k, v in os.environ.items() if not k.startswith("FEEDSTOCK_")}
    if extra:
        env.update(extra)
    return env


class MCPHTTP:
    """真实二进制 HTTP 模式进程；日志落临时文件，测试结束可扫描。"""

    def __init__(
        self,
        binary: Path,
        args: list[str],
        *,
        host: str = "127.0.0.1",
        port: int | None = None,
        use_tls: bool = False,
        ca_file: Path | None = None,
        env: dict[str, str] | None = None,
        log_dir: Path | None = None,
        listen_host: str | None = None,
    ):
        self.binary = Path(binary)
        self.host = host
        self.listen_host = listen_host or host
        self.port = port or free_port(host)
        self.use_tls = use_tls
        self.ca_file = ca_file
        self.args = args
        self.env = _clean_env(env)
        self.log_dir = Path(log_dir or tempfile.mkdtemp(prefix="mcp-http-log-"))
        self.log_dir.mkdir(parents=True, exist_ok=True)
        self.stdout_path = self.log_dir / "mcp-http.stdout"
        self.stderr_path = self.log_dir / "mcp-http.stderr"
        self.proc: subprocess.Popen[bytes] | None = None
        self._stdout_f = None
        self._stderr_f = None

    def start(self, timeout: float = 20.0) -> "MCPHTTP":
        listen = f"[{self.listen_host}]:{self.port}" if ":" in self.listen_host else f"{self.listen_host}:{self.port}"
        argv = [str(self.binary), "--transport", "http", "--listen", listen, *self.args]
        self._stdout_f = open(self.stdout_path, "wb")
        self._stderr_f = open(self.stderr_path, "wb")
        self.proc = subprocess.Popen(argv, stdin=subprocess.DEVNULL, stdout=self._stdout_f, stderr=self._stderr_f, env=self.env)
        deadline = time.time() + timeout
        last = ""
        while time.time() < deadline:
            if self.proc.poll() is not None:
                raise AssertionError(f"MCP HTTP 进程提前退出 code={self.proc.returncode}: {redact_secrets(self.logs()[:1200])}")
            try:
                self.request("GET", "/mcp", timeout=1.0)
                return self
            except Exception as exc:  # noqa: BLE001
                last = f"{type(exc).__name__}"
                time.sleep(0.05)
        raise AssertionError(f"MCP HTTP 未在 {timeout}s 内就绪（{last}）: {redact_secrets(self.logs()[:1200])}")

    def request(
        self,
        method: str,
        path: str,
        *,
        headers: Iterable[tuple[str, str]] | dict[str, str] | None = None,
        body: bytes | None = None,
        timeout: float = 15.0,
        chunked: bool = False,
    ) -> Resp:
        return http_call(
            self.host,
            self.port,
            method,
            path,
            headers=headers,
            body=body,
            tls=self.use_tls,
            ca_file=self.ca_file,
            timeout=timeout,
            chunked=chunked,
        )

    def post_mcp(
        self,
        payload: Any,
        *,
        pat: str | None = TEST_PAT,
        protocol_version: str | None = "2025-11-25",
        extra_headers: Iterable[tuple[str, str]] = (),
        raw: bytes | None = None,
        accept: str | None = "application/json, text/event-stream",
        content_type: str | None = "application/json",
        timeout: float = 15.0,
    ) -> Resp:
        body = raw if raw is not None else json.dumps(payload, ensure_ascii=False).encode("utf-8")
        headers: list[tuple[str, str]] = []
        if content_type is not None:
            headers.append(("Content-Type", content_type))
        if accept is not None:
            headers.append(("Accept", accept))
        if pat is not None:
            headers.append(("Authorization", "Bearer " + pat))
        if protocol_version is not None:
            headers.append(("MCP-Protocol-Version", protocol_version))
        headers.extend(extra_headers)
        return self.request("POST", "/mcp", headers=headers, body=body, timeout=timeout)

    def logs(self) -> str:
        parts = []
        for p in (self.stdout_path, self.stderr_path):
            if p.is_file():
                parts.append(p.read_text(encoding="utf-8", errors="replace"))
        return "".join(parts)

    def stop(self, timeout: float = 10.0) -> int:
        code = None
        if self.proc is not None:
            if self.proc.poll() is None:
                self.proc.send_signal(signal.SIGTERM)
                try:
                    code = self.proc.wait(timeout=timeout)
                except subprocess.TimeoutExpired:
                    self.proc.kill()
                    code = self.proc.wait(timeout=5)
            else:
                code = self.proc.returncode
            self.proc = None
        for f in (self._stdout_f, self._stderr_f):
            if f is not None:
                try:
                    f.close()
                except Exception:  # noqa: BLE001
                    pass
        self._stdout_f = None
        self._stderr_f = None
        return int(code) if code is not None else 0


# ---------------------------------------------------------------------------
# MCP stdio 进程
# ---------------------------------------------------------------------------
class MCPStdio:
    """真实二进制 stdio 模式进程：逐行 JSON-RPC，独立收集 stdout/stderr。"""

    _SENTINEL = object()

    def __init__(self, binary: Path, args: list[str], *, env: dict[str, str] | None = None):
        self.binary = Path(binary)
        self.args = args
        self.env = _clean_env(env)
        self.proc: subprocess.Popen[bytes] | None = None
        self._stdout_q: "queue.Queue[bytes | None]" = queue.Queue()
        self._stdout_lines: list[bytes] = []
        self._stderr_chunks: list[bytes] = []
        self._threads: list[threading.Thread] = []

    def start(self) -> "MCPStdio":
        argv = [str(self.binary), *self.args]
        self.proc = subprocess.Popen(argv, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE, env=self.env)
        t_out = threading.Thread(target=self._read_stdout, daemon=True)
        t_err = threading.Thread(target=self._read_stderr, daemon=True)
        t_out.start()
        t_err.start()
        self._threads = [t_out, t_err]
        return self

    def _read_stdout(self) -> None:
        assert self.proc is not None and self.proc.stdout is not None
        try:
            while True:
                line = self.proc.stdout.readline()
                if not line:
                    break
                self._stdout_lines.append(line)
                self._stdout_q.put(line)
        finally:
            self._stdout_q.put(None)

    def _read_stderr(self) -> None:
        assert self.proc is not None and self.proc.stderr is not None
        try:
            while True:
                chunk = self.proc.stderr.read(4096)
                if not chunk:
                    break
                self._stderr_chunks.append(chunk)
        except Exception:  # noqa: BLE001
            pass

    @property
    def stdout_bytes(self) -> bytes:
        return b"".join(self._stdout_lines)

    @property
    def stderr_text(self) -> str:
        return b"".join(self._stderr_chunks).decode("utf-8", "replace")

    def send_raw(self, data: bytes) -> None:
        assert self.proc is not None and self.proc.stdin is not None
        self.proc.stdin.write(data)
        self.proc.stdin.flush()

    def send_obj(self, obj: Any) -> None:
        self.send_raw(json.dumps(obj, ensure_ascii=False, separators=(",", ":")).encode("utf-8") + b"\n")

    def read_line(self, timeout: float = 10.0) -> bytes:
        try:
            line = self._stdout_q.get(timeout=timeout)
        except queue.Empty as exc:
            raise AssertionError(f"等待 stdout 协议消息超时（{timeout}s）；stderr={redact_secrets(self.stderr_text[-800:])}") from exc
        if line is None:
            raise AssertionError(f"stdout 已关闭（未收到期望响应）；stderr={redact_secrets(self.stderr_text[-800:])}")
        return line

    def read_json(self, timeout: float = 10.0) -> dict[str, Any]:
        line = self.read_line(timeout)
        try:
            obj = json.loads(line.decode("utf-8"))
        except Exception as exc:  # noqa: BLE001
            raise AssertionError(f"stdout 行不是合法 JSON: {line[:120]!r}（{exc}）") from exc
        if not isinstance(obj, dict):
            raise AssertionError(f"stdout 行不是 JSON 对象: {line[:120]!r}")
        return obj

    def assert_no_stdout(self, timeout: float = 0.4) -> None:
        try:
            line = self._stdout_q.get(timeout=timeout)
        except queue.Empty:
            return
        if line is None:
            # 进程已退出；放回哨兵不必要，直接通过（无输出）。
            return
        raise AssertionError(f"不期望的 stdout 协议输出: {line[:160]!r}")

    def request(self, method: str, params: Any = _SENTINEL, *, req_id: Any = 1, timeout: float = 10.0) -> dict[str, Any]:
        msg: dict[str, Any] = {"jsonrpc": "2.0", "id": req_id, "method": method}
        if params is not self._SENTINEL:
            msg["params"] = params
        self.send_obj(msg)
        return self.read_json(timeout=timeout)

    def notify(self, method: str, params: Any = _SENTINEL) -> None:
        msg: dict[str, Any] = {"jsonrpc": "2.0", "method": method}
        if params is not self._SENTINEL:
            msg["params"] = params
        self.send_obj(msg)

    def initialize(self, version: str = "2025-11-25", req_id: Any = 1) -> dict[str, Any]:
        return self.request(
            "initialize",
            {
                "protocolVersion": version,
                "capabilities": {},
                "clientInfo": {"name": "feedstock-mcp-test", "version": "1.0.0"},
            },
            req_id=req_id,
        )

    def call_tool(self, name: str, arguments: dict[str, Any], *, req_id: Any = 2, timeout: float = 15.0) -> dict[str, Any]:
        return self.request("tools/call", {"name": name, "arguments": arguments}, req_id=req_id, timeout=timeout)

    def wait_exit(self, timeout: float = 10.0) -> int:
        assert self.proc is not None
        try:
            code = self.proc.wait(timeout=timeout)
        except subprocess.TimeoutExpired:
            self.proc.kill()
            code = self.proc.wait(timeout=5)
        return int(code)

    def close(self) -> int:
        code = 0
        if self.proc is not None:
            try:
                if self.proc.stdin is not None:
                    self.proc.stdin.close()
            except Exception:  # noqa: BLE001
                pass
            code = self.wait_exit(timeout=10)
            for t in self._threads:
                t.join(timeout=2)
            for stream in (self.proc.stdout, self.proc.stderr):
                try:
                    if stream is not None:
                        stream.close()
                except Exception:  # noqa: BLE001
                    pass
            self.proc = None
        return code

    def kill(self) -> None:
        if self.proc is not None and self.proc.poll() is None:
            self.proc.kill()
            try:
                self.proc.wait(timeout=5)
            except Exception:  # noqa: BLE001
                pass


# ---------------------------------------------------------------------------
# 进程直接运行（配置/--help/--version）
# ---------------------------------------------------------------------------
@dataclass
class ProcessResult:
    code: int
    stdout: str
    stderr: str


def run_process(binary: Path, args: list[str], *, env: dict[str, str] | None = None, timeout: float = 30.0) -> ProcessResult:
    proc = subprocess.run(
        [str(binary), *args],
        stdin=subprocess.DEVNULL,
        capture_output=True,
        env=_clean_env(env),
        timeout=timeout,
    )
    return ProcessResult(
        proc.returncode,
        proc.stdout.decode("utf-8", "replace"),
        proc.stderr.decode("utf-8", "replace"),
    )


# ---------------------------------------------------------------------------
# 契约加载与 JSON Schema 子集校验
# ---------------------------------------------------------------------------
def load_json(path: Path) -> Any:
    with open(path, "r", encoding="utf-8") as f:
        return json.load(f)


def load_contract() -> dict[str, Any]:
    """加载 spec/mcp 机器可读契约与示例。"""
    tools = load_json(SPEC_MCP / "tools.json")
    server = load_json(SPEC_MCP / "server.json")
    errors = load_json(SPEC_MCP / "errors.json")
    tool_error_schema = load_json(SPEC_MCP / "schemas" / "tool-error.json")
    examples: dict[str, Any] = {}
    for p in sorted((SPEC_MCP / "examples").glob("*.json")):
        examples[p.name] = load_json(p)
    return {
        "tools": tools,
        "server": server,
        "errors": errors,
        "tool_error_schema": tool_error_schema,
        "examples": examples,
    }


class SchemaValidationError(AssertionError):
    pass


def _type_matches(expected: str, value: Any) -> bool:
    if expected == "object":
        return isinstance(value, dict)
    if expected == "array":
        return isinstance(value, list)
    if expected == "string":
        return isinstance(value, str)
    if expected == "boolean":
        return isinstance(value, bool)
    if expected == "integer":
        if isinstance(value, bool):
            return False
        return isinstance(value, int) or (isinstance(value, float) and value.is_integer())
    if expected == "number":
        return isinstance(value, (int, float)) and not isinstance(value, bool)
    if expected == "null":
        return value is None
    return True


def validate_schema(schema: dict[str, Any], value: Any, path: str = "$") -> None:
    """校验 JSON Schema 2020-12 的常用子集（本仓库 spec/mcp 使用的关键字）。

    支持：type/const/enum/pattern/format(uuid,date-time)/minLength/maxLength/
    minimum/maximum/minItems/maxItems/items/properties/required/additionalProperties。
    """
    if not isinstance(schema, dict):
        return
    if "const" in schema and value != schema["const"]:
        raise SchemaValidationError(f"{path}: 期望常量 {schema['const']!r}，实际 {value!r}")
    if "enum" in schema and value not in schema["enum"]:
        raise SchemaValidationError(f"{path}: 期望属于 {schema['enum']!r}，实际 {value!r}")
    expected_type = schema.get("type")
    if expected_type is not None and not _type_matches(expected_type, value):
        raise SchemaValidationError(f"{path}: 期望类型 {expected_type}，实际 {type(value).__name__}（{value!r}）")
    if isinstance(value, str):
        if "minLength" in schema and len(value) < schema["minLength"]:
            raise SchemaValidationError(f"{path}: 字符串长度 {len(value)} < minLength {schema['minLength']}")
        if "maxLength" in schema and len(value) > schema["maxLength"]:
            raise SchemaValidationError(f"{path}: 字符串长度 {len(value)} > maxLength {schema['maxLength']}")
        if "pattern" in schema and re.search(schema["pattern"], value) is None:
            raise SchemaValidationError(f"{path}: 不匹配 pattern {schema['pattern']}")
        fmt = schema.get("format")
        if fmt == "uuid" and not re.fullmatch(r"[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}", value):
            raise SchemaValidationError(f"{path}: 非法 uuid")
        if fmt == "date-time" and not re.fullmatch(r"\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d{1,9})?(Z|[+-]\d{2}:\d{2})", value):
            raise SchemaValidationError(f"{path}: 非法 date-time")
    if isinstance(value, (int, float)) and not isinstance(value, bool):
        if "minimum" in schema and value < schema["minimum"]:
            raise SchemaValidationError(f"{path}: {value} < minimum {schema['minimum']}")
        if "maximum" in schema and value > schema["maximum"]:
            raise SchemaValidationError(f"{path}: {value} > maximum {schema['maximum']}")
    if isinstance(value, list):
        if "minItems" in schema and len(value) < schema["minItems"]:
            raise SchemaValidationError(f"{path}: 数组长度 {len(value)} < minItems {schema['minItems']}")
        if "maxItems" in schema and len(value) > schema["maxItems"]:
            raise SchemaValidationError(f"{path}: 数组长度 {len(value)} > maxItems {schema['maxItems']}")
        if "items" in schema:
            for i, item in enumerate(value):
                validate_schema(schema["items"], item, f"{path}[{i}]")
    if isinstance(value, dict):
        props: dict[str, Any] = schema.get("properties", {})
        for req in schema.get("required", []):
            if req not in value:
                raise SchemaValidationError(f"{path}: 缺少必填字段 {req}")
        if schema.get("additionalProperties") is False:
            extra = [k for k in value if k not in props]
            if extra:
                raise SchemaValidationError(f"{path}: 多余字段 {sorted(extra)}")
        for k, v in value.items():
            if k in props:
                validate_schema(props[k], v, f"{path}.{k}")


def tools_by_name(contract: dict[str, Any]) -> dict[str, dict[str, Any]]:
    return {t["name"]: t for t in contract["tools"]["tools"]}


def validate_tool_success(result: dict[str, Any], tool: str, contract: dict[str, Any]) -> dict[str, Any]:
    """校验成功工具结果封装并返回 structuredContent。"""
    spec = tools_by_name(contract)[tool]
    if not isinstance(result, dict):
        raise SchemaValidationError("tool result 不是对象")
    if result.get("isError") is not False:
        raise SchemaValidationError(f"成功结果 isError 应为 false: {result!r}")
    content = result.get("content")
    if not isinstance(content, list) or len(content) != 1:
        raise SchemaValidationError("content 必须恰有 1 项")
    block = content[0]
    if block.get("type") != "text" or not isinstance(block.get("text"), str):
        raise SchemaValidationError("content[0] 必须是 text 块")
    structured = result.get("structuredContent")
    if not isinstance(structured, dict):
        raise SchemaValidationError("成功结果缺少 structuredContent 对象")
    try:
        text_value = json.loads(block["text"])
    except Exception as exc:  # noqa: BLE001
        raise SchemaValidationError(f"content[0].text 不是合法 JSON: {exc}") from exc
    if text_value != structured:
        raise SchemaValidationError("content[0].text 解析值与 structuredContent 不一致")
    validate_schema(spec["outputSchema"], structured, f"{tool}.structuredContent")
    if structured.get("schema_version") != "1":
        raise SchemaValidationError("structuredContent.schema_version 必须为 '1'")
    return structured


def validate_tool_error(result: dict[str, Any], contract: dict[str, Any]) -> dict[str, Any]:
    """校验工具错误结果封装并返回错误对象。"""
    if result.get("isError") is not True:
        raise SchemaValidationError(f"工具错误 isError 应为 true: {result!r}")
    if "structuredContent" in result:
        raise SchemaValidationError("工具错误结果不得包含 structuredContent")
    content = result.get("content")
    if not isinstance(content, list) or len(content) != 1:
        raise SchemaValidationError("错误结果 content 必须恰有 1 项")
    block = content[0]
    if block.get("type") != "text" or not isinstance(block.get("text"), str):
        raise SchemaValidationError("错误结果 content[0] 必须是 text 块")
    try:
        err = json.loads(block["text"])
    except Exception as exc:  # noqa: BLE001
        raise SchemaValidationError(f"错误文本不是合法 JSON: {exc}") from exc
    validate_schema(contract["tool_error_schema"], err, "tool-error")
    return err


def assert_tool_error(testcase, result: dict[str, Any], contract: dict[str, Any], code: str | None = None, request_id: str | None = None) -> dict[str, Any]:
    try:
        err = validate_tool_error(result, contract)
    except AssertionError as exc:
        testcase.fail(str(exc))
    if code is not None and err["code"] != code:
        testcase.fail(f"工具错误码期望 {code!r}，实际 {err['code']!r}")
    if request_id is not None and err["request_id"] != request_id:
        testcase.fail(f"工具错误 request_id 期望 {request_id!r}，实际 {err['request_id']!r}")
    return err


# ---------------------------------------------------------------------------
# 合成响应夹具（与 center/connector schema 对齐）
# ---------------------------------------------------------------------------
def owner_obj(user_id: str = OWNER_ID, display_name: str = "数据所有者") -> dict[str, Any]:
    return {"user_id": user_id, "display_name": display_name}


def file_obj(
    *,
    file_id: str = FILE_ID,
    path: str = "reports/2026/annual-report.md",
    summary: str = "2026 年度经营分析报告（合成测试数据）",
    content_hash: str = DEFAULT_HASH,
    classification: str = "L1",
    discoverability: str = "public",
    access_status: str = "direct",
    updated_at: str = UPDATED_AT,
    extra: dict[str, Any] | None = None,
) -> dict[str, Any]:
    obj: dict[str, Any] = {
        "file_id": file_id,
        "path": path,
        "summary": summary,
        "content_hash": content_hash,
        "classification": classification,
        "discoverability": discoverability,
        "access_status": access_status,
        "updated_at": updated_at,
    }
    if extra:
        obj.update(extra)
    return obj


def matched_file_obj(**kwargs: Any) -> dict[str, Any]:
    obj = file_obj(**kwargs)
    obj["matched_by"] = "keyword"
    return obj


def project_card(
    *,
    project_id: str = PROJECT_ID,
    connector_id: str = CONNECTOR_ID,
    connector_online: bool = True,
    project_name: str = "2026 年度经营分析",
    project_summary: str = "年度经营分析相关的报告与会议材料（合成测试数据）。",
    tags: list[str] | None = None,
    project_max_classification: str = "L1",
    owner: dict[str, Any] | None = None,
    updated_at: str = UPDATED_AT,
    matched_files: list[dict[str, Any]] | None = None,
    access_summary: str = "direct",
    extra: dict[str, Any] | None = None,
) -> dict[str, Any]:
    obj: dict[str, Any] = {
        "project_id": project_id,
        "connector_id": connector_id,
        "connector_online": connector_online,
        "project_name": project_name,
        "project_summary": project_summary,
        "tags": tags if tags is not None else ["年度报告", "财务"],
        "project_max_classification": project_max_classification,
        "owner": owner or owner_obj(),
        "updated_at": updated_at,
        "matched_files": matched_files if matched_files is not None else [],
        "access_summary": access_summary,
    }
    if extra:
        obj.update(extra)
    return obj


def search_page(
    *,
    items: list[dict[str, Any]] | None = None,
    page: int = 1,
    page_size: int = 10,
    total: int | None = None,
) -> dict[str, Any]:
    if items is None:
        items = [project_card(matched_files=[matched_file_obj()])]
    return {
        "schema_version": "1",
        "items": items,
        "page": page,
        "page_size": page_size,
        "total": len(items) if total is None else total,
    }


def project_detail(
    *,
    project_id: str = PROJECT_ID,
    connector_id: str = CONNECTOR_ID,
    project_name: str = "2026 年度经营分析",
    project_summary: str = "年度经营分析相关的报告与会议材料（合成测试数据）。",
    tags: list[str] | None = None,
    project_max_classification: str = "L1",
    owner: dict[str, Any] | None = None,
    discoverability: str = "public",
    updated_at: str = UPDATED_AT,
    connector_online: bool = True,
    files: list[dict[str, Any]] | None = None,
    extra: dict[str, Any] | None = None,
) -> dict[str, Any]:
    obj: dict[str, Any] = {
        "project_id": project_id,
        "connector_id": connector_id,
        "project_name": project_name,
        "project_summary": project_summary,
        "tags": tags if tags is not None else ["年度报告", "财务"],
        "project_max_classification": project_max_classification,
        "owner": owner or owner_obj(),
        "discoverability": discoverability,
        "updated_at": updated_at,
        "connector_online": connector_online,
        "files": files if files is not None else [file_obj()],
    }
    if extra:
        obj.update(extra)
    return obj


def grant_obj(
    *,
    grant_id: str = GRANT_ID,
    resource_type: str = "file",
    resource_id: str = FILE_ID,
    subject_id: str = USER_ID,
    action: str = "fetch_raw",
    state: str = "pending",
    purpose: str = "复盘重点客户案例，准备分享材料",
    created_at: str = UPDATED_AT,
    expires_at: str | None = EXPIRES_AT,
    extra: dict[str, Any] | None = None,
) -> dict[str, Any]:
    obj: dict[str, Any] = {
        "grant_id": grant_id,
        "resources": [{"type": resource_type, "id": resource_id}],
        "subject": {"type": "user", "id": subject_id},
        "action": action,
        "state": state,
        "purpose": purpose,
        "created_at": created_at,
    }
    if expires_at is not None:
        obj["expires_at"] = expires_at
    if extra:
        obj.update(extra)
    return obj


def ticket_obj(
    *,
    ticket: str = TEST_TICKET,
    file_id: str = FILE_ID,
    file_hash: str = DEFAULT_HASH,
    connector_url: str = "",
    expires_at: str = EXPIRES_AT,
) -> dict[str, Any]:
    return {
        "schema_version": "1",
        "ticket": ticket,
        "file_id": file_id,
        "file_hash": file_hash,
        "connector_url": connector_url,
        "expires_at": expires_at,
    }


# ---------------------------------------------------------------------------
# FakeStack + 测试基类
# ---------------------------------------------------------------------------
class FakeStack:
    """一套完整离线测试环境：PKI、fake 中心、fake 连接器、下载目录与 PAT 文件。"""

    def __init__(self, directory: Path, *, pat: str = TEST_PAT, user_id: str = USER_ID):
        self.dir = Path(directory)
        self.dir.mkdir(parents=True, exist_ok=True)
        self.pki = TestPKI(self.dir / "pki")
        self.pat = pat
        self.user_id = user_id
        self.center = FakeCenter(self.pki, pat=pat, user_id=user_id)
        self.connector = FakeConnector(self.pki)
        self.download_dir = self.dir / "downloads"
        os.makedirs(self.download_dir, mode=0o700, exist_ok=True)
        os.chmod(self.download_dir, 0o700)
        self.pat_file = self.dir / "pat"
        self.pat_file.write_text(pat + "\n", encoding="utf-8")
        os.chmod(self.pat_file, 0o600)
        register_secret("pats", pat)
        register_secret("tickets", self.connector.ticket)
        register_secret("raw_markers", RAW_MARKER)

    @property
    def ca_file(self) -> Path:
        return self.pki.ca_cert

    @property
    def center_url(self) -> str:
        return self.center.base_url

    def stdio_args(self, extra: Iterable[str] = ()) -> list[str]:
        return [
            "--center-url", self.center_url,
            "--download-dir", str(self.download_dir),
            "--ca-file", str(self.ca_file),
            "--pat-file", str(self.pat_file),
            *extra,
        ]

    def http_args(self, extra: Iterable[str] = ()) -> list[str]:
        # 非 --listen 相关参数；MCPHTTP 负责追加 --transport/--listen。
        return [
            "--center-url", self.center_url,
            "--download-dir", str(self.download_dir),
            "--ca-file", str(self.ca_file),
            *extra,
        ]

    def close(self) -> None:
        self.center.close()
        self.connector.close()


def require_binary() -> None:
    if not DEFAULT_BINARY.is_file():
        raise AssertionError(f"未找到 MCP 二进制 {DEFAULT_BINARY}；请先运行 bash tests/mcp/run.sh（会构建二进制）")
