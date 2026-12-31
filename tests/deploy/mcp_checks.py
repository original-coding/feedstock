#!/usr/bin/env python3
"""连接器内嵌本地 MCP 实栈校验辅助。

供 `run_deploy_verification.py`（独立包）与 `run_offline_package_verification.py`（容器离线包）复用：
通过真实明文 HTTP 访问已安装连接器的 `POST http://127.0.0.1:<MCP_PORT>/mcp`（无需 CA），按
`spec/mcp/` 机器可读契约断言 initialize / tools/list / 五工具（3 中心 + 2 本地只读）/ 本地工具最小包络 /
loopback / Host 白名单 / PAT / Origin / 方法 / 媒体类型 / 协议版本 / 下载工具不存在等行为；并断言
HTTPS 端口 `/mcp` 已移除、MCP 端口不提供 `/v1/*` 与 `/health`、监听地址仅为回环。

只做断言与响应解析；不打印请求体、PAT 或 secret，不写日志文件。需要精确控制 `Host` 头
（缺失/重复/白名单外）的用例使用原始 socket 请求，不经过 urllib 的 Host 规范化。
"""
from __future__ import annotations

import http.client
import json
import re
import shutil
import socket
import subprocess
import uuid
from pathlib import Path

from e2e_common import Res, http_request, expect, expect_eq

ROOT = Path(__file__).resolve().parent.parent.parent
_SERVER_SPEC = json.loads((ROOT / "spec" / "mcp" / "server.json").read_text(encoding="utf-8"))
# `mcp config` 与帮助文本中的 agent CLI 下载命令（与 src/internal/connector/instance/configutil.go
# 及 scripts/check-deploy-static.py 一致）；MCP 工具/initialize 只说明使用 agent CLI download。
MCP_DOWNLOAD_COMMAND = (
    "feedstock-connector-agent --work-root <data> download --project-id <uuid> --file-id <uuid> --out <path>"
)
_INSTRUCTIONS = _SERVER_SPEC["initialize_result"]["instructions"]
if "feedstock-connector-agent" not in _INSTRUCTIONS or "download" not in _INSTRUCTIONS:
    raise RuntimeError("spec/mcp/server.json initialize_result.instructions 未指向 feedstock-connector-agent download")
if re.search(r"feedstock-connector-(?:download|ingest)|feedstock-connector (?:ingest|download)(?!-agent)", _INSTRUCTIONS):
    raise RuntimeError("spec/mcp/server.json initialize_result.instructions 仍引用旧 agent 工具/旧主 CLI 命令")
MCP_GUIDE_MD = ROOT / "src" / "internal" / "agentguide" / "guide.md"

PROTOCOL_DEFAULT = "2025-11-25"
PROTOCOL_OTHER = "2025-06-18"
PROTOCOL_UNSUPPORTED = "2026-07-28"
TOOL_ORDER = [
    "feedstock_search_projects",
    "feedstock_get_project",
    "feedstock_request_access",
    "feedstock_get_ingest_guide",
    "feedstock_get_ingest_work_root",
]
LOCAL_TOOL_NAMES = ["feedstock_get_ingest_guide", "feedstock_get_ingest_work_root"]
CENTER_TOOL_NAMES = TOOL_ORDER[:3]
TRANSPORT_ID_RE = re.compile(r"^[A-Za-z0-9_.-]{1,128}$")
DOWNLOAD_TOOL_NAME = "feedstock_download_file"
REQUEST_ID_HEADER = "X-Request-Id"
# initialize.instructions 禁止出现的自身凭据/运维/旧命令内容（与 spec/mcp 与静态门禁一致）。
INSTRUCTIONS_FORBIDDEN_RE = re.compile(
    r"feedstock-connector-(?:download|ingest)|feedstock-connector (?:ingest|download)(?!-agent)|"
    r"ca trust|FEEDSTOCK_PAT|secrets/pat\.txt|connector\.json|install\.env|ca_cert_file|tls\.key|"
    r"--pat-file|--pat\b|--config\b|--home\b|\bPAT\b|\bCA\b|无需\s*(?:部署\s*)?CA"
)


# ---------------------------------------------------------------------------
# 规范与通用工具
# ---------------------------------------------------------------------------
def load_mcp_spec(root: Path) -> dict:
    """读取 `spec/mcp/{server,tools,errors}.json` 作为断言唯一事实源。"""
    base = Path(root) / "spec" / "mcp"
    return {
        "server": json.loads((base / "server.json").read_text(encoding="utf-8")),
        "tools": json.loads((base / "tools.json").read_text(encoding="utf-8")),
        "errors": json.loads((base / "errors.json").read_text(encoding="utf-8")),
    }


def connector_package_version(root: Path) -> str:
    """连接器应用版本（`serverInfo.version` 跟随 `src/cmd/feedstock-connector/VERSION`）。"""
    return (Path(root) / "src" / "cmd" / "feedstock-connector" / "VERSION").read_text(encoding="utf-8").strip()


def lan_ipv4() -> str | None:
    """返回本机非 loopback IPv4（无则 None）；不发送任何网络包。"""
    s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    try:
        s.connect(("192.0.2.1", 9))
        ip = s.getsockname()[0]
        if ip and not ip.startswith("127."):
            return ip
    except OSError:
        pass
    finally:
        s.close()
    try:
        for info in socket.getaddrinfo(socket.gethostname(), None, socket.AF_INET):
            ip = info[4][0]
            if ip and not ip.startswith("127."):
                return ip
    except OSError:
        pass
    return None


def _header(res: Res, name: str) -> str:
    if not res.headers:
        return ""
    return str(res.headers.get(name) or "").strip()


def transport_request_id(res: Res) -> str:
    """响应头 `X-Request-Id`（传输 request_id）。"""
    return _header(res, REQUEST_ID_HEADER)


def _no_cors_headers(res: Res, label: str) -> None:
    for name in (res.headers.keys() if res.headers else ()):
        expect(not name.lower().startswith("access-control-"), f"{label} 不应返回 CORS 响应头 {name}")


def expect_json_equal(actual, expected, label: str) -> None:
    """JSON 值深度相等；失败时只输出差异位置（不回显长内容）。"""
    if actual == expected:
        return
    if isinstance(actual, dict) and isinstance(expected, dict):
        missing = [k for k in expected if k not in actual]
        extra = [k for k in actual if k not in expected]
        differing = [k for k in expected if k in actual and actual[k] != expected[k]]
        raise AssertionError(
            f"{label}: JSON 不一致（缺失={missing[:8]} 多余={extra[:8]} 不同={differing[:8]}）"
        )
    if isinstance(actual, list) and isinstance(expected, list):
        raise AssertionError(f"{label}: 数组不一致（实际长度={len(actual)} 期望长度={len(expected)}）")
    raise AssertionError(
        f"{label}: 值不一致（实际类型={type(actual).__name__} 期望类型={type(expected).__name__}）"
    )


def assert_no_forbidden(res: Res, forbidden: list[str] | tuple[str, ...], label: str) -> None:
    """响应体/响应头不得包含指定敏感字面量（PAT、凭据、查询词、用途等）。"""
    text = (res.text or "") + "\n" + "\n".join(f"{k}: {v}" for k, v in (res.headers.items() if res.headers else ()))
    for value in forbidden:
        if isinstance(value, str) and len(value) >= 6:
            expect(value not in text, f"{label} 响应命中敏感/禁止回显内容（长度 {len(value)} 的字面量）")


# ---------------------------------------------------------------------------
# 请求客户端
# ---------------------------------------------------------------------------
class McpProbe:
    """针对单个连接器本地 MCP 端点（HTTP 回环）或 HTTPS 端点的真实 HTTP 客户端。"""

    def __init__(self, url: str, pat: str | None, ca: Path | str | None = None, *, label: str = "mcp",
                 headers: dict[str, str] | None = None):
        self.url = url
        self.pat = pat
        # 仅访问 HTTPS 端口（旧 `/mcp` 404 断言/非 MCP 回归）时使用；HTTP MCP 端点不使用 CA。
        self.ca = str(ca) if ca is not None else None
        self.label = label
        self.headers = dict(headers or {})

    @classmethod
    def from_client_config(cls, client_config: dict, ca: Path | str | None = None, *, label: str = "mcp") -> "McpProbe":
        """按 `mcp config --client` 输出的 `url`/`headers` 构建客户端（headers 原样发送）。"""
        entry = client_config["mcpServers"]["feedstock_mcp"]
        return cls(entry["url"], None, ca, label=label, headers=entry["headers"])

    def request(
        self,
        *,
        method: str = "POST",
        payload: dict | None = None,
        body: bytes | str | None = None,
        pat: str | None = "__default__",
        authorization: str | None = "__default__",
        headers: dict[str, str] | None = None,
        protocol_version: str | None = PROTOCOL_DEFAULT,
        origin: str | None = None,
        accept: str | None = "application/json, text/event-stream",
        content_type: str | None = "application/json",
        ca: str | None | object = "__default__",
        timeout: float = 30,
    ) -> Res:
        h: dict[str, str] = dict(self.headers)
        if content_type is not None:
            h["Content-Type"] = content_type
        if accept is not None:
            h["Accept"] = accept
        if authorization != "__default__":
            if authorization is not None:
                h["Authorization"] = authorization
        elif pat is not None:
            token = self.pat if pat == "__default__" else pat
            if token is not None:
                h["Authorization"] = f"Bearer {token}"
        if protocol_version is not None:
            h["MCP-Protocol-Version"] = protocol_version
        if origin is not None:
            h["Origin"] = origin
        if headers:
            h.update(headers)
        raw: bytes | None = None
        if body is not None:
            raw = body.encode("utf-8") if isinstance(body, str) else body
        elif payload is not None:
            raw = json.dumps(payload, ensure_ascii=False).encode("utf-8")
        use_ca = self.ca if ca == "__default__" else ca
        return http_request(self.url, method, headers=h, body=raw, timeout=timeout, ca=use_ca)

    # -- 高层 JSON-RPC 请求 ------------------------------------------------
    def initialize(
        self,
        *,
        protocol_version: str = PROTOCOL_DEFAULT,
        req_id=1,
        pat: str | None = "__default__",
        protocol_header: str | None = None,
        headers: dict[str, str] | None = None,
        ca: str | None | object = "__default__",
    ) -> Res:
        payload = {
            "jsonrpc": "2.0",
            "id": req_id,
            "method": "initialize",
            "params": {
                "protocolVersion": protocol_version,
                "capabilities": {},
                "clientInfo": {"name": "feedstock-e2e", "version": "1.0.0"},
            },
        }
        return self.request(
            payload=payload, pat=pat, protocol_version=protocol_header, headers=headers, ca=ca
        )

    def tools_list(
        self,
        *,
        req_id=2,
        pat: str | None = "__default__",
        protocol_version: str | None = PROTOCOL_DEFAULT,
        headers: dict[str, str] | None = None,
    ) -> Res:
        return self.request(
            payload={"jsonrpc": "2.0", "id": req_id, "method": "tools/list"},
            pat=pat,
            protocol_version=protocol_version,
            headers=headers,
        )

    def call_tool(
        self,
        name: str,
        arguments: dict | None = None,
        *,
        req_id=3,
        pat: str | None = "__default__",
        protocol_version: str | None = PROTOCOL_DEFAULT,
        headers: dict[str, str] | None = None,
        origin: str | None = None,
        ca: str | None | object = "__default__",
    ) -> Res:
        params: dict = {"name": name}
        if arguments is not None:
            params["arguments"] = arguments
        return self.request(
            payload={"jsonrpc": "2.0", "id": req_id, "method": "tools/call", "params": params},
            pat=pat,
            protocol_version=protocol_version,
            headers=headers,
            origin=origin,
            ca=ca,
        )

    def ping(self, *, req_id=6, protocol_version: str | None = PROTOCOL_DEFAULT) -> Res:
        return self.request(
            payload={"jsonrpc": "2.0", "id": req_id, "method": "ping"},
            protocol_version=protocol_version,
        )

    def notify(self, method: str = "notifications/initialized", *, protocol_version: str | None = PROTOCOL_DEFAULT) -> Res:
        return self.request(payload={"jsonrpc": "2.0", "method": method}, protocol_version=protocol_version)


# ---------------------------------------------------------------------------
# 原始 HTTP 请求（精确控制 Host 头）/ 回环绑定探测
# ---------------------------------------------------------------------------
def raw_http_request(port: int, *, method: str = "POST", path: str = "/mcp",
                     headers: list[tuple[str, str]] | None = None, body: bytes = b"",
                     host: str = "127.0.0.1", timeout: float = 20.0) -> Res:
    """发送原始 HTTP/1.1 请求：不自动补全 Host，用于缺失/重复/Host 白名单外等精确断言。"""
    conn = http.client.HTTPConnection(host, port, timeout=timeout)
    try:
        conn.putrequest(method, path, skip_host=True, skip_accept_encoding=True)
        for name, value in headers or []:
            conn.putheader(name, value)
        if body:
            conn.putheader("Content-Length", str(len(body)))
        conn.endheaders(body or None)
        resp = conn.getresponse()
        raw = resp.read()
        return Res(resp.status, resp.headers, raw, f"http://{host}:{port}{path}")
    except OSError as exc:
        raise AssertionError(f"原始 HTTP 请求 {method} {path} 失败: {type(exc).__name__}: {str(exc)[:120]}") from exc
    finally:
        conn.close()


def _init_payload(req_id=1, protocol_version: str = PROTOCOL_DEFAULT) -> dict:
    return {
        "jsonrpc": "2.0",
        "id": req_id,
        "method": "initialize",
        "params": {
            "protocolVersion": protocol_version,
            "capabilities": {},
            "clientInfo": {"name": "feedstock-e2e", "version": "1.0.0"},
        },
    }


def _post_headers(pat: str | None = None, *, hosts: list[str] | None = None,
                  protocol: bool = True, content_type: str | None = "application/json") -> list[tuple[str, str]]:
    h: list[tuple[str, str]] = []
    for host in hosts or []:
        h.append(("Host", host))
    if content_type is not None:
        h.append(("Content-Type", content_type))
    h.append(("Accept", "application/json, text/event-stream"))
    if pat is not None:
        h.append(("Authorization", f"Bearer {pat}"))
    if protocol:
        h.append(("MCP-Protocol-Version", PROTOCOL_DEFAULT))
    return h


def listening_addresses(port: int) -> list[str] | None:
    """返回本机监听在指定端口的本地地址列表（`ss -ltnH`）；无 `ss` 时返回 None。"""
    if not shutil.which("ss"):
        return None
    proc = subprocess.run(["ss", "-ltnH"], capture_output=True, text=True, timeout=15)
    out: list[str] = []
    for line in (proc.stdout or "").splitlines():
        parts = line.split()
        if len(parts) < 4:
            continue
        local = parts[3]
        if ":" in local and local.rsplit(":", 1)[1] == str(port):
            out.append(local)
    return sorted(set(out))


def expect_mcp_loopback_only(port: int, lan_ip: str | None, *, label: str = "mcp") -> None:
    """MCP 端口仅绑定 127.0.0.1；非 loopback 地址不可达（TCP 拒绝/不可连接）。"""
    addrs = listening_addresses(port)
    if addrs is not None:
        expect(bool(addrs), f"{label} 未在监听地址中找到 MCP 端口 {port}")
        expect_eq(addrs, [f"127.0.0.1:{port}"], f"{label} MCP 端口应仅监听 127.0.0.1:{port}（实际 {addrs}）")
    if lan_ip:
        try:
            sock = socket.create_connection((lan_ip, port), timeout=1.5)
        except OSError:
            sock = None
        if sock is not None:
            sock.close()
            raise AssertionError(f"{label} MCP 端口不应在非 loopback 地址 {lan_ip}:{port} 可连接")


# ---------------------------------------------------------------------------
# 断言
# ---------------------------------------------------------------------------
def expect_mcp_jsonrpc(
    res: Res,
    *,
    label: str,
    status: int = 200,
    expect_id="__default__",
    request_id: str | None = None,
) -> dict:
    expect_eq(res.status, status, f"{label} HTTP 状态")
    ct = _header(res, "Content-Type").split(";")[0].strip().lower()
    expect_eq(ct, "application/json", f"{label} Content-Type")
    rid = _header(res, REQUEST_ID_HEADER)
    expect(bool(TRANSPORT_ID_RE.fullmatch(rid)), f"{label} 缺少合法 {REQUEST_ID_HEADER}: {rid!r}")
    if request_id is not None:
        expect_eq(rid, request_id, f"{label} {REQUEST_ID_HEADER} 回显")
    expect_eq(_header(res, "Cache-Control"), "no-store", f"{label} Cache-Control")
    expect_eq(_header(res, "Mcp-Session-Id"), "", f"{label} 不应签发 Mcp-Session-Id")
    _no_cors_headers(res, label)
    doc = res.data
    expect(isinstance(doc, dict), f"{label} 响应体应为 JSON 对象")
    expect_eq(doc.get("jsonrpc"), "2.0", f"{label} jsonrpc")
    if expect_id != "__default__":
        expect_eq(doc.get("id"), expect_id, f"{label} JSON-RPC id")
    return doc


def expect_mcp_rpc_error(
    res: Res,
    *,
    label: str,
    code: int,
    expect_id="__default__",
    data: dict | None = None,
    status: int = 200,
) -> dict:
    doc = expect_mcp_jsonrpc(res, label=label, status=status, expect_id=expect_id)
    err = doc.get("error")
    expect(isinstance(err, dict), f"{label} 应返回 JSON-RPC error")
    expect_eq(err.get("code"), code, f"{label} JSON-RPC 错误码")
    expect(isinstance(err.get("message"), str) and len(err["message"]) > 0, f"{label} error.message 为空")
    if data is not None:
        expect_json_equal(err.get("data"), data, f"{label} error.data")
    return err


def expect_mcp_problem(res: Res, spec: dict, key: str, *, label: str) -> dict:
    """断言传输层 problem 响应与 `spec/mcp/errors.json` 的 endpoint_errors 条目一致。"""
    e = spec["errors"]["endpoint_errors"][key]
    expect_eq(res.status, e["status"], f"{label} HTTP 状态")
    ct = _header(res, "Content-Type").split(";")[0].strip().lower()
    expect_eq(ct, "application/problem+json", f"{label} Content-Type")
    expect_eq(_header(res, "Cache-Control"), "no-store", f"{label} Cache-Control")
    rid = _header(res, REQUEST_ID_HEADER)
    expect(bool(TRANSPORT_ID_RE.fullmatch(rid)), f"{label} 缺少合法 {REQUEST_ID_HEADER}: {rid!r}")
    _no_cors_headers(res, label)
    doc = res.data
    expect(isinstance(doc, dict), f"{label} problem 响应应为 JSON 对象")
    expect_eq(doc.get("status"), e["status"], f"{label} problem.status")
    expect_eq(doc.get("code"), e["code"], f"{label} problem.code")
    expect_eq(doc.get("type"), f"urn:feedstock:error:{e['code']}", f"{label} problem.type")
    expect_eq(doc.get("request_id"), rid, f"{label} problem.request_id")
    expect_eq(doc.get("instance"), rid, f"{label} problem.instance")
    expect(isinstance(doc.get("title"), str) and len(doc["title"]) > 0, f"{label} problem.title 为空")
    if "detail" in e:
        expect_eq(doc.get("detail"), e["detail"], f"{label} problem.detail")
    if e.get("www_authenticate"):
        expect_eq(_header(res, "WWW-Authenticate"), e["www_authenticate"], f"{label} WWW-Authenticate")
    else:
        expect_eq(_header(res, "WWW-Authenticate"), "", f"{label} 不应带 WWW-Authenticate")
    if e.get("allow"):
        expect_eq(_header(res, "Allow"), e["allow"], f"{label} Allow 头")
    return doc


def _expected_initialize(spec: dict, protocol_version: str) -> dict:
    """按协商规则构造期望 result：受支持请求版本原样回显，不支持版本回退默认版本。"""
    server = spec["server"]
    effective = protocol_version if protocol_version in server["protocol_versions"] else server["default_protocol_version"]
    expected = json.loads(json.dumps(server["initialize_result"]))
    expected["protocolVersion"] = effective
    return expected


def expect_mcp_initialize(
    probe: McpProbe,
    spec: dict,
    *,
    label: str,
    protocol_version: str = PROTOCOL_DEFAULT,
    req_id=1,
    protocol_header: str | None = None,
    headers: dict[str, str] | None = None,
    request_id: str | None = None,
    forbidden: list[str] | tuple[str, ...] = (),
) -> dict:
    """`initialize` 结果应与 `spec/mcp/server.json` 的 initialize_result 完全一致。"""
    res = probe.initialize(
        protocol_version=protocol_version, req_id=req_id, protocol_header=protocol_header, headers=headers
    )
    doc = expect_mcp_jsonrpc(
        res,
        label=f"{label} initialize({protocol_version})",
        expect_id=req_id,
        request_id=request_id,
    )
    result = doc.get("result")
    expect(isinstance(result, dict), f"{label} initialize 缺少 result")
    expect_json_equal(
        result, _expected_initialize(spec, protocol_version), f"{label} initialize 结果应与 spec/mcp/server.json 一致"
    )
    assert_no_forbidden(res, forbidden, f"{label} initialize")
    return result


def expect_mcp_tools_list(probe: McpProbe, spec: dict, *, label: str, req_id=5, forbidden=()) -> dict:
    """`tools/list` 结果应与 `spec/mcp/tools.json` 完全一致（五工具、固定顺序、无下载工具）。"""
    res = probe.tools_list(req_id=req_id)
    doc = expect_mcp_jsonrpc(res, label=f"{label} tools/list", expect_id=req_id)
    result = doc.get("result")
    expect(isinstance(result, dict), f"{label} tools/list 缺少 result")
    expect_json_equal(result, spec["tools"], f"{label} tools/list 应与 spec/mcp/tools.json 一致")
    names = [t.get("name") for t in (result.get("tools") or []) if isinstance(t, dict)]
    expect_eq(names, TOOL_ORDER, f"{label} 工具名/顺序")
    expect(DOWNLOAD_TOOL_NAME not in names, f"{label} tools/list 不应包含 {DOWNLOAD_TOOL_NAME}")
    expect("nextCursor" not in result, f"{label} tools/list 不应分页")
    assert_no_forbidden(res, forbidden, f"{label} tools/list")
    return result


def expect_mcp_endpoint_contract(
    probe: McpProbe,
    spec: dict,
    *,
    label: str,
    expected_version: str | None = None,
    forbidden: list[str] | tuple[str, ...] = (),
) -> dict:
    """协议/认证/本地限制/错误映射的完整端点契约（不依赖中心在线或数据）。"""
    errors = spec["errors"]
    supported = list(spec["server"]["protocol_versions"])
    assert supported == [PROTOCOL_DEFAULT, PROTOCOL_OTHER]
    expected_ver = expected_version or spec["server"]["initialize_result"]["serverInfo"]["version"]

    # 1) initialize：默认版本与客户端提供的传输请求 ID 回显。
    init = expect_mcp_initialize(
        probe, spec, label=label, req_id=1, headers={REQUEST_ID_HEADER: "mcp-e2e-init-01"},
        request_id="mcp-e2e-init-01", forbidden=forbidden,
    )
    expect_eq((init.get("serverInfo") or {}).get("name"), "feedstock_mcp", f"{label} serverInfo.name")
    expect_eq((init.get("serverInfo") or {}).get("version"), expected_ver, f"{label} serverInfo.version 应跟随连接器版本")
    instructions = init.get("instructions") or ""
    for token in ("feedstock 数据接入", "feedstock_search_projects", "feedstock_get_project",
                  "feedstock_request_access", "feedstock_get_ingest_guide", "feedstock_get_ingest_work_root",
                  "feedstock-connector-agent", "guide", "validate", "ingest", "download",
                  "本地 MCP", "HTTP 回环"):
        expect(token in instructions, f"{label} initialize.instructions 缺少 {token!r}")
    # 必须指向新 agent CLI 下载；不得出现自身凭据/CA/旧命令/旧下载工具。
    expect("feedstock_download_file" not in instructions, f"{label} instructions 不应提及下载工具")
    bad_instr = INSTRUCTIONS_FORBIDDEN_RE.search(instructions)
    expect(not bad_instr, f"{label} initialize.instructions 含禁止的自身凭据/运维/旧命令内容（{bad_instr.group(0) if bad_instr else ''!r}）")

    # 2) 协议版本协商：受支持版本原样回显；不支持版本回退到默认版本；不支持的头部 400 -32602。
    other = expect_mcp_initialize(probe, spec, label=label, protocol_version=PROTOCOL_OTHER, req_id=2)
    expect_eq(other.get("protocolVersion"), PROTOCOL_OTHER, f"{label} 2025-06-18 协商回显")
    fallback = expect_mcp_initialize(probe, spec, label=label, protocol_version=PROTOCOL_UNSUPPORTED, req_id=3)
    expect_eq(fallback.get("protocolVersion"), PROTOCOL_DEFAULT, f"{label} 不支持版本应回退默认版本")
    bad_header = probe.initialize(protocol_version=PROTOCOL_OTHER, req_id=4, protocol_header=PROTOCOL_UNSUPPORTED)
    expect_mcp_rpc_error(
        bad_header, label=f"{label} initialize 不支持协议头", code=-32602, expect_id=4,
        data={"supported": supported, "requested": PROTOCOL_UNSUPPORTED}, status=400,
    )

    # 3) tools/list：精确五工具（3 中心 + 2 本地只读）且无下载工具。
    expect_mcp_tools_list(probe, spec, label=label, req_id=5, forbidden=forbidden)

    # 4) ping / 通知（无会话、202 空体）。
    ping = probe.ping(req_id=6)
    ping_doc = expect_mcp_jsonrpc(ping, label=f"{label} ping", expect_id=6)
    expect_eq(ping_doc.get("result"), {}, f"{label} ping result")
    note = probe.notify("notifications/initialized")
    expect_eq(note.status, 202, f"{label} notifications/initialized 状态")
    expect_eq((note.raw or b"").strip(), b"", f"{label} notifications/initialized 应为空响应体")
    expect(bool(TRANSPORT_ID_RE.fullmatch(_header(note, REQUEST_ID_HEADER))), f"{label} 通知缺少 X-Request-Id")
    expect_eq(_header(note, "Cache-Control"), "no-store", f"{label} 通知 Cache-Control")
    expect_eq(_header(note, "Mcp-Session-Id"), "", f"{label} 通知不应签发 Mcp-Session-Id")

    # 5) 认证：缺失/非法/错误 PAT（含 initialize 与 tools/list），401 + WWW-Authenticate。
    expect_mcp_problem(probe.initialize(pat=None), spec, "authorization_missing", label=f"{label} initialize 无 PAT")
    expect_mcp_problem(
        probe.tools_list(pat=None), spec, "authorization_missing", label=f"{label} tools/list 无 PAT"
    )
    expect_mcp_problem(
        probe.request(
            payload={"jsonrpc": "2.0", "id": 17, "method": "tools/list"},
            authorization="Basic abcdef",
        ),
        spec, "pat_mismatch", label=f"{label} 非 Bearer 认证",
    )
    wrong = "fspat_wrong_" + uuid.uuid4().hex
    expect_mcp_problem(
        probe.initialize(pat=wrong), spec, "pat_mismatch", label=f"{label} initialize 错误 PAT"
    )

    # 6) Origin 拒绝（任意 Origin；在鉴权与读体前）。
    expect_mcp_problem(
        probe.request(payload={"jsonrpc": "2.0", "id": 7, "method": "ping"}, origin="https://evil.example"),
        spec, "origin_present", label=f"{label} Origin 拒绝",
    )
    expect_mcp_problem(
        probe.request(
            payload={"jsonrpc": "2.0", "id": 8, "method": "initialize"},
            origin="null", pat=None, protocol_version=None,
        ),
        spec, "origin_present", label=f"{label} Origin 优先于鉴权",
    )

    # 7) 方法限制：GET/DELETE/OPTIONS → 405 + Allow: POST。
    for method in ("GET", "DELETE", "OPTIONS"):
        res = probe.request(method=method, payload=None, body=b"", content_type=None, protocol_version=None)
        expect_mcp_problem(res, spec, "method_not_post", label=f"{label} {method} 方法")

    # 8) 路径必须精确 /mcp（/mcp/ → 404）。
    slash_probe = McpProbe(probe.url.rstrip("/") + "/", probe.pat, probe.ca, label=label)
    expect_mcp_problem(
        slash_probe.request(payload={"jsonrpc": "2.0", "id": 9, "method": "ping"}),
        spec, "path_not_mcp", label=f"{label} /mcp/ 路径",
    )

    # 9) 媒体类型与 Accept（errors.json 的 mcp_codes 仅列码/状态，此处按契约直接断言）。
    bad_accept = probe.request(payload={"jsonrpc": "2.0", "id": 10, "method": "ping"}, accept="text/plain")
    expect_eq(bad_accept.status, 406, f"{label} 不可接受 Accept 状态")
    expect_eq((bad_accept.data or {}).get("code"), "mcp.not_acceptable", f"{label} 不可接受 Accept 错误码")
    expect_eq(_header(bad_accept, "Content-Type").split(";")[0].strip().lower(), "application/problem+json",
              f"{label} 不可接受 Accept Content-Type")
    bad_ct = probe.request(payload={"jsonrpc": "2.0", "id": 11, "method": "ping"}, content_type="text/plain")
    expect_eq(bad_ct.status, 415, f"{label} 不支持 Content-Type 状态")
    expect_eq((bad_ct.data or {}).get("code"), "mcp.unsupported_media_type", f"{label} 不支持 Content-Type 错误码")
    bad_ce = probe.request(
        payload={"jsonrpc": "2.0", "id": 12, "method": "ping"}, headers={"Content-Encoding": "gzip"}
    )
    expect_eq(bad_ce.status, 415, f"{label} 不支持 Content-Encoding 状态")
    expect_eq((bad_ce.data or {}).get("code"), "mcp.unsupported_media_type", f"{label} 不支持 Content-Encoding 错误码")

    # 10) MCP-Protocol-Version：非 initialize 缺失/不支持 → 400 -32602。
    missing_ver = probe.request(
        payload={"jsonrpc": "2.0", "id": 13, "method": "tools/list"}, protocol_version=None
    )
    expect_mcp_rpc_error(
        missing_ver, label=f"{label} 缺协议版本头", code=-32602, expect_id=13,
        data={"supported": supported, "requested": None}, status=400,
    )
    bad_ver = probe.request(
        payload={"jsonrpc": "2.0", "id": 14, "method": "ping"}, protocol_version=PROTOCOL_UNSUPPORTED
    )
    expect_mcp_rpc_error(
        bad_ver, label=f"{label} 不支持协议版本头", code=-32602, expect_id=14,
        data={"supported": supported, "requested": PROTOCOL_UNSUPPORTED}, status=400,
    )

    # 11) 非法 JSON → 400 -32700（先于版本校验）。
    malformed = probe.request(body=b"{oops", protocol_version=None)
    expect_mcp_rpc_error(malformed, label=f"{label} 非法 JSON", code=-32700, expect_id=None, status=400)

    # 12) 无下载工具：未知工具（含 feedstock_download_file）→ 200 + -32602。
    unknown = probe.call_tool(
        DOWNLOAD_TOOL_NAME,
        {"project_id": str(uuid.uuid4()), "file_id": str(uuid.uuid4()), "out": "/tmp/x"},
        req_id=15,
    )
    err = expect_mcp_rpc_error(unknown, label=f"{label} 下载工具不存在", code=-32602, expect_id=15)
    expect("Unknown tool" in (err.get("message") or ""), f"{label} 未知工具错误信息异常")

    # 13) 参数校验在访问中心前完成：未知字段 → 200 + isError mcp.invalid_arguments。
    invalid = probe.call_tool(
        "feedstock_search_projects", {"candidate_k": 3, "q": "should-not-be-sent"}, req_id=16
    )
    expect_tool_error(
        invalid, label=f"{label} 未知参数", req_id=16, code="mcp.invalid_arguments",
        forbidden=list(forbidden) + ["should-not-be-sent"],
    )

    return {
        "server": init.get("serverInfo"),
        "tools": list(TOOL_ORDER),
        "local_tools": list(LOCAL_TOOL_NAMES),
        "instructions_has_download": True,
        "instructions_has_ingest_guide": True,
    }


def expect_mcp_host_allowlist(port: int, pat: str, spec: dict, *, label: str = "mcp") -> None:
    """Host 白名单：仅 127.0.0.1/localhost/[::1]:<mcp_port>（大小写不敏感、端口精确）。

    Host 存在但非白名单（其他主机/端口、缺端口）→ 403 host_not_allowed；缺失或重复 Host 属 HTTP/1.1
    协议层非法请求，Go net/http 在进入 MCP handler 前返回 400（仍为拒绝；不要求 403，见 mcp handler 单测）。
    """
    body = json.dumps(_init_payload(req_id=1), ensure_ascii=False).encode("utf-8")
    valid = [f"127.0.0.1:{port}", f"localhost:{port}", f"LOCALHOST:{port}", f"[::1]:{port}"]
    for host in valid:
        res = raw_http_request(port, headers=_post_headers(pat, hosts=[host]), body=body)
        doc = expect_mcp_jsonrpc(res, label=f"{label} Host 允许 {host}", expect_id=1)
        expect_json_equal(
            doc.get("result"), _expected_initialize(spec, PROTOCOL_DEFAULT), f"{label} Host 允许 {host} initialize 结果"
        )
    invalid = [
        ("缺失", []),
        ("其他主机", ["evil.example"]),
        ("其他端口", [f"127.0.0.1:{port + 1}"]),
        ("localhost 其他端口", [f"localhost:{port + 1}"]),
        ("缺端口", ["127.0.0.1"]),
        ("重复 Host", [f"127.0.0.1:{port}", f"127.0.0.1:{port}"]),
    ]
    for name, hosts in invalid:
        res = raw_http_request(port, headers=_post_headers(pat, hosts=hosts), body=body)
        if name in ("缺失", "重复 Host"):
            expect(res.status in (400, 403),
                   f"{label} Host 拒绝（{name}）HTTP 状态应为 400（协议层）或 403（handler），实际 {res.status}")
            if res.status == 403:
                expect_mcp_problem(res, spec, "host_not_allowed", label=f"{label} Host 拒绝（{name}）")
            continue
        expect_mcp_problem(res, spec, "host_not_allowed", label=f"{label} Host 拒绝（{name}）")


def expect_mcp_local_surface(port: int, pat: str, spec: dict, *, label: str = "mcp") -> None:
    """MCP 端口只提供 POST /mcp：`/v1/*`、`/health`、根路径等一律 404（不代理其他接口）。"""
    host = f"127.0.0.1:{port}"
    cases = [
        ("GET", "/health", None),
        ("POST", "/health", b"{}"),
        ("POST", "/v1/projects/ingest", b"{}"),
        ("POST", "/v1/files/content", b"{}"),
        ("GET", "/v1/files/content", None),
        ("GET", "/", None),
        ("POST", "/mcp/", b"{}"),
        ("POST", "/MCP", b"{}"),
    ]
    for method, path, body in cases:
        headers = _post_headers(pat, hosts=[host]) if body is not None else [("Host", host), ("Accept", "application/json")]
        res = raw_http_request(port, method=method, path=path, headers=headers, body=body or b"")
        expect_mcp_problem(res, spec, "path_not_mcp", label=f"{label} MCP 端口 {method} {path}")


def expect_mcp_https_endpoint_gone(https_port: int, ca: Path | str, pat: str, spec: dict, *,
                                   label: str = "mcp") -> None:
    """HTTPS 连接器端口不再提供 `/mcp`：POST/GET 均 404 resource.not_found（旧端点已移除）。"""
    base = f"https://127.0.0.1:{https_port}/mcp"
    probe = McpProbe(base, pat, ca, label=label)
    res = probe.initialize(pat=pat)
    expect_mcp_problem(res, spec, "path_not_mcp", label=f"{label} HTTPS POST /mcp")
    res_get = probe.request(method="GET", payload=None, body=b"", content_type=None, protocol_version=None)
    expect_mcp_problem(res_get, spec, "path_not_mcp", label=f"{label} HTTPS GET /mcp")


def expect_mcp_pat_not_configured(probe: McpProbe, spec: dict, *, label: str) -> dict:
    """PAT 文件缺失/不可读/为空 → 503 service.unavailable。"""
    return expect_mcp_problem(probe.initialize(), spec, "pat_not_configured", label=f"{label} PAT 未配置")


def expect_tool_success(
    res: Res,
    *,
    label: str,
    req_id: int,
    forbidden: list[str] | tuple[str, ...] = (),
) -> dict:
    """断言 MCP 工具成功结果（HTTP 200、isError=false、schema_version/request_id、text==structuredContent）。"""
    doc = expect_mcp_jsonrpc(res, label=label, expect_id=req_id)
    result = doc.get("result")
    expect(isinstance(result, dict), f"{label} 缺少 result")
    expect_eq(result.get("isError"), False, f"{label} isError")
    content = result.get("content")
    expect(isinstance(content, list) and len(content) == 1, f"{label} content 应恰有 1 项")
    expect_eq(content[0].get("type"), "text", f"{label} content[0].type")
    structured = result.get("structuredContent")
    expect(isinstance(structured, dict), f"{label} 缺少 structuredContent 对象")
    try:
        parsed = json.loads(content[0].get("text") or "")
    except Exception:  # noqa: BLE001
        raise AssertionError(f"{label} content[0].text 不是合法 JSON")
    expect_json_equal(parsed, structured, f"{label} content[0].text 应等于 structuredContent")
    expect_eq(structured.get("schema_version"), "1", f"{label} schema_version")
    rid = structured.get("request_id")
    expect(isinstance(rid, str) and bool(TRANSPORT_ID_RE.fullmatch(rid)), f"{label} structuredContent.request_id 非法")
    assert_no_forbidden(res, forbidden, label)
    return structured


def expect_tool_error(
    res: Res,
    *,
    label: str,
    req_id: int,
    code: str | None = None,
    codes: tuple[str, ...] | None = None,
    forbidden: list[str] | tuple[str, ...] = (),
) -> dict:
    """断言 MCP 工具错误结果（HTTP 200、isError=true、无 structuredContent、text 仅 code/message/request_id）。"""
    doc = expect_mcp_jsonrpc(res, label=label, expect_id=req_id)
    result = doc.get("result")
    expect(isinstance(result, dict), f"{label} 缺少 result")
    expect_eq(result.get("isError"), True, f"{label} isError")
    expect("structuredContent" not in result, f"{label} 工具错误不应带 structuredContent")
    content = result.get("content")
    expect(isinstance(content, list) and len(content) == 1, f"{label} content 应恰有 1 项")
    expect_eq(content[0].get("type"), "text", f"{label} content[0].type")
    try:
        err = json.loads(content[0].get("text") or "")
    except Exception:  # noqa: BLE001
        raise AssertionError(f"{label} 工具错误 text 不是合法 JSON")
    expect(isinstance(err, dict), f"{label} 工具错误应为 JSON 对象")
    expect_eq(sorted(err.keys()), ["code", "message", "request_id"], f"{label} 工具错误字段")
    expect(isinstance(err.get("message"), str) and 0 < len(err["message"]) <= 512, f"{label} 工具错误 message 长度")
    expect(
        isinstance(err.get("request_id"), str) and bool(TRANSPORT_ID_RE.fullmatch(err["request_id"])),
        f"{label} 工具错误 request_id 非法",
    )
    if code is not None:
        expect_eq(err.get("code"), code, f"{label} 工具错误 code")
    if codes is not None:
        expect(err.get("code") in codes, f"{label} 工具错误 code 应为 {codes} 之一，实际 {err.get('code')}")
    assert_no_forbidden(res, forbidden, label)
    return err



# ---------------------------------------------------------------------------
# 本地只读工具（feedstock_get_ingest_guide / feedstock_get_ingest_work_root）最小包络
# ---------------------------------------------------------------------------
WORK_ROOT_UNAVAILABLE_CODE = "mcp.work_root_unavailable"
WORK_ROOT_UNAVAILABLE_MESSAGE = "The ingest work root is unavailable for this instance."
# 指南正文禁用的自身凭据/配置/旧命令内容（业务凭据治理提示保留，不在此列）。
LOCAL_GUIDE_FORBIDDEN_RE = re.compile(
    r"secrets/pat\.txt|connector\.json|install\.env|--pat-file|--pat\b|--config\b|--home\b|"
    r"FEEDSTOCK_PAT|ca trust|ca_cert_file|tls\.key|\bPAT\b|\bCA\b|"
    r"feedstock-connector-(?:download|ingest)|feedstock-connector (?:ingest|download)(?!-agent)"
)
AGENT_GUIDE_TITLE = "# feedstock 数据接入指南"


def guide_text() -> str:
    """唯一 agent 指南源文本（MCP guide 与 agent CLI guide 必须逐字节一致）。"""
    return MCP_GUIDE_MD.read_text(encoding="utf-8")


def expect_local_guide(
    res: Res,
    *,
    label: str,
    req_id: int,
    forbidden: list[str] | tuple[str, ...] = (),
    expected_text: str | None = None,
) -> str:
    """断言 `feedstock_get_ingest_guide`：原始 Markdown、无 structuredContent、无 schema/request_id。"""
    doc = expect_mcp_jsonrpc(res, label=label, expect_id=req_id)
    result = doc.get("result")
    expect(isinstance(result, dict), f"{label} 缺少 result")
    expect_eq(result.get("isError"), False, f"{label} isError")
    expect("structuredContent" not in result, f"{label} 本地 guide 不应带 structuredContent")
    expect("schema_version" not in result and "request_id" not in result,
           f"{label} 本地 guide 结果不应带 schema_version/request_id")
    content = result.get("content")
    expect(isinstance(content, list) and len(content) == 1, f"{label} content 应恰有 1 项")
    expect_eq(content[0].get("type"), "text", f"{label} content[0].type")
    text = content[0].get("text") or ""
    expect(isinstance(text, str) and text.strip() != "", f"{label} guide 正文为空")
    expected = guide_text() if expected_text is None else expected_text
    expect_eq(text, expected, f"{label} 指南正文应与 src/internal/agentguide/guide.md 逐字节一致")
    expect(text.startswith(AGENT_GUIDE_TITLE), f"{label} 指南应含“feedstock 数据接入”标题")
    bad = LOCAL_GUIDE_FORBIDDEN_RE.search(text)
    expect(not bad, f"{label} 指南含禁止的自身凭据/配置/旧命令内容（{bad.group(0) if bad else ''!r}）")
    assert_no_forbidden(res, forbidden, label)
    return text


def expect_local_work_root(
    res: Res,
    *,
    label: str,
    req_id: int,
    expected_root: Path | str | None = None,
    forbidden: list[str] | tuple[str, ...] = (),
) -> dict:
    """断言 `feedstock_get_ingest_work_root`：最小 JSON `{work_root}`、无 schema_version/request_id。"""
    doc = expect_mcp_jsonrpc(res, label=label, expect_id=req_id)
    result = doc.get("result")
    expect(isinstance(result, dict), f"{label} 缺少 result")
    expect_eq(result.get("isError"), False, f"{label} isError")
    expect("schema_version" not in result and "request_id" not in result,
           f"{label} 本地工作根结果不应带 schema_version/request_id")
    content = result.get("content")
    expect(isinstance(content, list) and len(content) == 1, f"{label} content 应恰有 1 项")
    expect_eq(content[0].get("type"), "text", f"{label} content[0].type")
    try:
        parsed = json.loads(content[0].get("text") or "")
    except Exception:  # noqa: BLE001
        raise AssertionError(f"{label} content[0].text 不是合法 JSON")
    expect(isinstance(parsed, dict), f"{label} 工作根结果应为 JSON 对象")
    expect_eq(list(parsed.keys()), ["work_root"], f"{label} 工作根字段应仅 work_root")
    structured = result.get("structuredContent")
    expect(isinstance(structured, dict), f"{label} 缺少 structuredContent 对象")
    expect_json_equal(parsed, structured, f"{label} content[0].text 应等于 structuredContent")
    expect_eq(list(structured.keys()), ["work_root"], f"{label} structuredContent 字段应仅 work_root")
    root = parsed.get("work_root")
    expect(isinstance(root, str) and root != "" and root.startswith("/"), f"{label} work_root 应为非空绝对路径")
    expect(root != "/data" and not root.rstrip("/") == "/data", f"{label} work_root 不得返回容器内 /data")
    if expected_root is not None:
        expect_eq(root, str(expected_root), f"{label} work_root 应为宿主数据目录")
    assert_no_forbidden(res, forbidden, label)
    return parsed


def expect_local_work_root_unavailable(
    res: Res,
    *,
    label: str,
    req_id: int,
    forbidden: list[str] | tuple[str, ...] = (),
) -> dict:
    """断言工作根不可用错误：`mcp.work_root_unavailable` 安全消息，且不泄露 `/data`。"""
    err = expect_tool_error(
        res, label=label, req_id=req_id, code=WORK_ROOT_UNAVAILABLE_CODE,
        forbidden=[*forbidden, "/data"],
    )
    expect_eq(err.get("message"), WORK_ROOT_UNAVAILABLE_MESSAGE, f"{label} 工作根不可用安全消息")
    return err


# ---------------------------------------------------------------------------
# `feedstock-connector mcp config` 契约（--json 完整诊断 / --client 可直接粘贴）
# ---------------------------------------------------------------------------
MCP_CONFIG_JSON_FIELDS = [
    "transport", "url", "headers", "ca_file", "ca_fingerprint", "data_dir",
    "download_command", "mcpServers", "instructions",
]
MCP_CLIENT_TOP_LEVEL_FIELDS = ["mcpServers"]
MCP_CLIENT_SERVER_KEY = "feedstock_mcp"
MCP_CLIENT_ENTRY_FIELDS = ["url", "headers"]


def assert_mcp_client_config_data(data: dict, *, label: str, mcp_port: int, pat: str) -> dict:
    """断言 `mcp config --client` 输出：顶层仅 mcpServers，feedstock_mcp 仅 url（HTTP 回环）/headers（无 type/CA）。"""
    expect(isinstance(data, dict), f"{label} 输出应为 JSON 对象")
    expect_eq(list(data.keys()), MCP_CLIENT_TOP_LEVEL_FIELDS, f"{label} 顶层字段/顺序（仅 mcpServers）")
    servers = data.get("mcpServers")
    expect(isinstance(servers, dict), f"{label} mcpServers 应为对象")
    expect_eq(list(servers.keys()), [MCP_CLIENT_SERVER_KEY], f"{label} 服务 key")
    entry = servers.get(MCP_CLIENT_SERVER_KEY)
    expect(isinstance(entry, dict), f"{label} feedstock_mcp 应为对象")
    expect_eq(list(entry.keys()), MCP_CLIENT_ENTRY_FIELDS, f"{label} feedstock_mcp 字段/顺序（仅 url 与 headers，无 type）")
    expect_eq(entry.get("url"), f"http://127.0.0.1:{mcp_port}/mcp", f"{label} url")
    expect_eq(entry.get("headers"), {"Authorization": f"Bearer {pat}"}, f"{label} headers")
    return entry


def assert_mcp_config_data(
    data: dict,
    *,
    label: str,
    mcp_port: int,
    pat: str,
    data_dir: Path | str,
    ca_file: Path | str,
    install_kind: str,
) -> None:
    """断言 `mcp config --json` 的字段/值（字段顺序、HTTP URL、PAT、CA/指纹保留、data_dir、下载命令、片段、说明）。"""
    import deploy_helpers as H  # 延迟导入：mcp_checks 也可独立用于轻量脚本

    expect_eq(list(data.keys()), MCP_CONFIG_JSON_FIELDS, f"{label} 字段/顺序")
    expect_eq(data.get("transport"), "streamable-http", f"{label} transport")
    expect_eq(list(data.get("headers") or {}), ["Authorization"], f"{label} headers 仅 Authorization")
    url = f"http://127.0.0.1:{mcp_port}/mcp"
    expect_eq(data.get("url"), url, f"{label} url")
    headers = {"Authorization": f"Bearer {pat}"}
    expect_json_equal(data.get("headers"), headers, f"{label} headers")
    expect_json_equal(
        data.get("mcpServers"), {"feedstock_mcp": {"url": url, "headers": headers}},
        f"{label} mcpServers",
    )
    expect("mcp_servers" not in data, f"{label} 不应再输出 mcp_servers")
    expect_eq(data.get("ca_file"), str(ca_file), f"{label} ca_file")
    expect_eq(
        data.get("ca_fingerprint"), H.cert_fingerprint(ca_file), f"{label} ca_fingerprint 应与 CA 独立重算一致"
    )
    expect_eq(data.get("data_dir"), str(data_dir), f"{label} data_dir")
    expect_eq(data.get("download_command"), MCP_DOWNLOAD_COMMAND, f"{label} download_command")
    expect(not re.search(r"feedstock-connector-(?:download|ingest)|feedstock-connector (?:ingest|download)(?!-agent)",
                         str(data.get("download_command") or "")),
           f"{label} download_command 仍指向旧 agent 工具/旧主 CLI")
    instr = data.get("instructions") or ""
    for token in ("feedstock-connector-agent", "feedstock_get_ingest_guide", "feedstock_get_ingest_work_root",
                  "guide/validate/ingest/download", "仅同主机", "HTTP 回环", "无需 CA", "ca trust",
                  "检索", "详情", "申请"):
        expect(token in instr, f"{label} instructions 缺少 {token!r}")
    expect("https://" not in instr, f"{label} instructions 不应再提示 HTTPS MCP")
    for forbidden in ("feedstock-connector-download", "feedstock-connector-ingest",
                      "feedstock-connector ingest", "feedstock-connector download"):
        expect(forbidden not in instr, f"{label} instructions 不应再指向旧命令 {forbidden!r}")
    if install_kind == "container":
        expect("/data" in instr, f"{label} 容器 instructions 应说明容器内数据目录 /data")
    else:
        expect("/data" not in instr, f"{label} 独立包 instructions 不应提及容器 /data")
