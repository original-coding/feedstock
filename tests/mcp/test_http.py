"""Streamable HTTP 传输测试（真实构建的二进制 + fake 中心）。

覆盖：Bearer 认证与中心 /auth/me 镜像、MCP-Protocol-Version、Origin 白名单、
路径/方法/媒体类型/大小顺序、通知 202、JSON-RPC 错误、无会话/无 SSE/无 CORS、
回环明文与非回环 TLS 配置、代理环境变量忽略与日志安全。
"""
from __future__ import annotations

import json
import shutil
import tempfile
import unittest
from pathlib import Path

import harness as H


class HTTPBase(unittest.TestCase):
    def setUp(self):
        H.require_binary()
        self.tmp = Path(tempfile.mkdtemp(prefix="mcp-http-"))
        self.stack = H.FakeStack(self.tmp)
        self.servers: list[H.MCPHTTP] = []
        self.logs_dir = self.tmp / "logs"
        self.logs_dir.mkdir(parents=True, exist_ok=True)
        self.addCleanup(shutil.rmtree, self.tmp, ignore_errors=True)
        self.addCleanup(self.stack.close)

    def start_http(
        self,
        extra_args: list[str] | None = None,
        *,
        use_tls: bool = False,
        listen_host: str = "127.0.0.1",
        host: str = "127.0.0.1",
        env: dict[str, str] | None = None,
        center_url: str | None = None,
    ) -> H.MCPHTTP:
        args = self.stack.http_args(extra_args or [])
        if center_url is not None:
            # 替换 --center-url 的值（用于不可达中心测试）
            idx = args.index("--center-url")
            args[idx + 1] = center_url
        srv = H.MCPHTTP(
            H.DEFAULT_BINARY,
            args,
            host=host,
            listen_host=listen_host,
            use_tls=use_tls,
            ca_file=self.stack.ca_file,
            env=env,
            log_dir=self.logs_dir / f"http-{len(self.servers)}",
        )
        srv.start()
        self.servers.append(srv)
        return srv

    def tearDown(self):
        for srv in self.servers:
            try:
                srv.stop()
            except Exception:  # noqa: BLE001
                pass

    # --- 断言辅助 ---
    def assert_problem(self, resp: H.Resp, status: int, code: str, *, www_auth: bool = False) -> dict:
        self.assertEqual(resp.status, status, f"HTTP 状态期望 {status}，实际 {resp.status}；body={H.redact_secrets(resp.text[:200])}")
        self.assertEqual(resp.header("content-type"), "application/problem+json")
        self.assertEqual(resp.header("cache-control"), "no-store")
        rid = resp.header("x-request-id")
        self.assertTrue(rid, "problem 响应必须带 X-Request-Id")
        data = resp.data
        self.assertIsInstance(data, dict, "problem 响应必须是 JSON 对象")
        self.assertEqual(data.get("status"), status)
        self.assertEqual(data.get("code"), code)
        self.assertEqual(data.get("type"), f"urn:feedstock:error:{code}")
        self.assertTrue(data.get("title"))
        self.assertEqual(data.get("request_id"), rid)
        if www_auth:
            self.assertEqual(resp.header("www-authenticate"), 'Bearer realm="feedstock-mcp"')
        return data

    def assert_jsonrpc(self, resp: H.Resp, status: int = 200) -> dict:
        self.assertEqual(resp.status, status, f"HTTP 状态期望 {status}，实际 {resp.status}；body={H.redact_secrets(resp.text[:200])}")
        self.assertEqual(resp.header("content-type"), "application/json")
        self.assertTrue(resp.header("x-request-id"))
        self.assertEqual(resp.header("cache-control"), "no-store")
        data = resp.data
        self.assertIsInstance(data, dict)
        self.assertEqual(data.get("jsonrpc"), "2.0")
        return data

    def raw_post(self, srv: H.MCPHTTP, payload: bytes, headers: list[tuple[str, str]], *, chunked: bool = False) -> H.Resp:
        return srv.request("POST", "/mcp", headers=headers, body=payload, chunked=chunked)


class HTTPFlowTest(HTTPBase):
    def test_initialize_notifications_tools_and_error_envelopes(self):
        srv = self.start_http()
        contract = H.load_contract()

        # initialize：版本头可选；无会话、无 SSE、无 CORS；X-Request-Id/no-store 必有
        init_resp = srv.post_mcp(
            {
                "jsonrpc": "2.0",
                "id": 1,
                "method": "initialize",
                "params": {"protocolVersion": "2025-11-25", "capabilities": {}, "clientInfo": {"name": "t", "version": "1"}},
            },
            protocol_version=None,
        )
        init = self.assert_jsonrpc(init_resp)
        self.assertEqual(init["id"], 1)
        self.assertEqual(init["result"], contract["server"]["initialize_result"])
        self.assertNotIn("mcp-session-id", init_resp.header_names(), "不得签发 Mcp-Session-Id")
        for h in init_resp.header_names():
            self.assertFalse(h.startswith("access-control-"), f"不得返回 CORS 头 {h}")
        self.assertNotIn("text/event-stream", init_resp.header("content-type", "") or "")

        # 通知 → 202 空响应体，不设 Content-Type
        note = srv.post_mcp({"jsonrpc": "2.0", "method": "notifications/initialized"})
        self.assertEqual(note.status, 202)
        self.assertEqual(note.raw, b"")
        self.assertIsNone(note.header("content-type"), "202 通知响应不应设置 Content-Type")
        self.assertTrue(note.header("x-request-id"))
        self.assertEqual(note.header("cache-control"), "no-store")
        # 未知通知也 202
        note2 = srv.post_mcp({"jsonrpc": "2.0", "method": "notifications/whatever", "params": {"x": 1}})
        self.assertEqual(note2.status, 202)
        self.assertEqual(note2.raw, b"")

        # 客户端发送 Mcp-Session-Id / Last-Event-ID 被忽略且不回显
        listing_resp = srv.post_mcp(
            {"jsonrpc": "2.0", "id": 2, "method": "tools/list"},
            extra_headers=[("Mcp-Session-Id", "client-session-1"), ("Last-Event-ID", "evt-1")],
        )
        listing = self.assert_jsonrpc(listing_resp)
        self.assertEqual(listing["result"]["tools"], contract["tools"]["tools"])
        self.assertNotIn("mcp-session-id", listing_resp.header_names())

        # ping / 未知方法 / 未知工具 / 工具错误都走 JSON-RPC（HTTP 200）
        ping = self.assert_jsonrpc(srv.post_mcp({"jsonrpc": "2.0", "id": 3, "method": "ping"}))
        self.assertEqual(ping["result"], {})
        unknown = self.assert_jsonrpc(srv.post_mcp({"jsonrpc": "2.0", "id": 4, "method": "no/such"}))
        self.assertEqual(unknown["error"]["code"], -32601)
        unknown_tool = self.assert_jsonrpc(
            srv.post_mcp({"jsonrpc": "2.0", "id": 5, "method": "tools/call", "params": {"name": "nope", "arguments": {}}})
        )
        self.assertEqual(unknown_tool["error"]["code"], -32602)
        bad_args = self.assert_jsonrpc(
            srv.post_mcp({"jsonrpc": "2.0", "id": 6, "method": "tools/call", "params": {"name": "feedstock_search_projects", "arguments": {"rrf_k": 3}}})
        )
        self.assertIs(bad_args["result"]["isError"], True)
        H.assert_tool_error(self, bad_args["result"], contract, code="mcp.invalid_arguments")

        # tools/list 也要求有效 PAT
        no_auth_list = srv.post_mcp({"jsonrpc": "2.0", "id": 7, "method": "tools/list"}, pat=None)
        self.assert_problem(no_auth_list, 401, "auth.login_required", www_auth=True)

    def test_http_tools_call_request_id_correlates_with_center(self):
        srv = self.start_http()
        contract = H.load_contract()
        self.stack.center.on("/api/v1/search", lambda req: H.json_reply(200, H.search_page()))
        resp = srv.post_mcp(
            {
                "jsonrpc": "2.0",
                "id": 11,
                "method": "tools/call",
                "params": {"name": "feedstock_search_projects", "arguments": {"q": "年度报告"}},
            },
            extra_headers=[("X-Client-Request-Id", "ignored")],
        )
        data = self.assert_jsonrpc(resp)
        structured = H.validate_tool_success(data["result"], "feedstock_search_projects", contract)
        rid = resp.header("x-request-id")
        self.assertEqual(structured["request_id"], rid, "HTTP 工具结果 request_id 应与响应 X-Request-Id 一致")
        reqs = self.stack.center.requests_for("/api/v1/search")
        self.assertEqual(len(reqs), 1)
        self.assertEqual(reqs[0].header("x-request-id"), rid, "MCP 应把同一 request_id 传给中心")
        # 工具调用期间 /auth/me 已由传输层验证（请求头带 Bearer）；PAT 只发中心
        self.assertEqual(reqs[0].header("authorization"), "Bearer " + H.TEST_PAT)
        self.assertEqual(self.stack.center.requests_for("/api/v1/auth/me")[0].header("authorization"), "Bearer " + H.TEST_PAT)
        H.assert_text_clean(self, srv.logs(), "HTTP MCP 日志")
        self.assertNotIn(H.TEST_PAT, resp.text)
        self.assertNotIn(H.RAW_MARKER, resp.text)


class HTTPAuthTest(HTTPBase):
    def test_missing_and_malformed_authorization(self):
        srv = self.start_http()
        body = json.dumps({"jsonrpc": "2.0", "id": 1, "method": "ping"}).encode()
        base = [("Content-Type", "application/json"), ("Accept", "application/json"), ("MCP-Protocol-Version", "2025-11-25")]

        # 缺少 Authorization → 401 auth.login_required + WWW-Authenticate；中心未被调用
        resp = self.raw_post(srv, body, base)
        self.assert_problem(resp, 401, "auth.login_required", www_auth=True)
        self.assertEqual(self.stack.center.requests_for("/api/v1/auth/me"), [])

        # 非法 Bearer 格式 → 401 auth.token_invalid + WWW-Authenticate；中心未被调用
        for value in ("Basic abc", "Bearer", "Bearer ", "Bearer a b", "Token abc", "Bearer\tabc def"):
            resp = self.raw_post(srv, body, [*base, ("Authorization", value)])
            self.assert_problem(resp, 401, "auth.token_invalid", www_auth=True)
            self.assertEqual(resp.header("www-authenticate"), 'Bearer realm="feedstock-mcp"')
        self.assertEqual(self.stack.center.requests_for("/api/v1/auth/me"), [], "头格式非法时不应调用中心")

        # scheme 大小写不敏感
        resp = self.raw_post(srv, body, [*base, ("Authorization", "bEaReR " + H.TEST_PAT)])
        self.assert_jsonrpc(resp)

    def test_wrong_token_mirrors_center_problem_and_revalidates_each_request(self):
        srv = self.start_http()
        body = json.dumps({"jsonrpc": "2.0", "id": 1, "method": "ping"}).encode()
        # 错 token：中心返回 401 problem；MCP 镜像状态/错误码/request_id，并带 WWW-Authenticate
        resp = srv.post_mcp({"jsonrpc": "2.0", "id": 1, "method": "ping"}, pat="wrong-pat-token-0123456789")
        data = self.assert_problem(resp, 401, "auth.token_invalid", www_auth=True)
        self.assertEqual(data["request_id"], resp.header("x-request-id"))
        self.assertEqual(data["type"], "urn:feedstock:error:auth.token_invalid")
        # 中心收到 X-Request-Id，且响应 request_id 用它
        me_reqs = self.stack.center.requests_for("/api/v1/auth/me")
        self.assertEqual(len(me_reqs), 1)
        self.assertEqual(me_reqs[0].header("x-request-id"), resp.header("x-request-id"))

        # 不缓存鉴权：中心接受旧 token 后换 token，旧 token 立即失效
        ok = srv.post_mcp({"jsonrpc": "2.0", "id": 2, "method": "ping"})
        self.assert_jsonrpc(ok)
        self.stack.center.pat = "rotated-pat-token-0123456789abcdef"
        rejected = srv.post_mcp({"jsonrpc": "2.0", "id": 3, "method": "ping"})
        self.assert_problem(rejected, 401, "auth.token_invalid", www_auth=True)
        self.assertEqual(len(self.stack.center.requests_for("/api/v1/auth/me")), 3, "每次 POST 都应重新调用 /auth/me")

    def test_center_auth_problem_variants_are_mirrored(self):
        srv = self.start_http()
        # 中心带自定义 request_id / title / detail 的 401 → 镜像
        self.stack.center.on(
            "/api/v1/auth/me",
            lambda req: H.problem_reply(401, "auth.token_expired", request_id="center-rid-001", detail="The access token has expired.", title="Token expired"),
        )
        resp = srv.post_mcp({"jsonrpc": "2.0", "id": 1, "method": "ping"}, pat="any-token-0123456789")
        data = self.assert_problem(resp, 401, "auth.token_expired", www_auth=True)
        self.assertEqual(data["request_id"], "center-rid-001")
        self.assertEqual(resp.header("x-request-id"), "center-rid-001")
        self.assertEqual(data["detail"], "The access token has expired.")

        # 403 账号禁用：镜像 403（不带 WWW-Authenticate）
        self.stack.center.on("/api/v1/auth/me", lambda req: H.problem_reply(403, "auth.account_disabled", detail="The account is disabled."))
        resp2 = srv.post_mcp({"jsonrpc": "2.0", "id": 2, "method": "ping"}, pat="any-token-0123456789")
        data2 = self.assert_problem(resp2, 403, "auth.account_disabled", www_auth=False)
        self.assertEqual(data2["detail"], "The account is disabled.")
        self.assertIsNone(resp2.header("www-authenticate"))

        # 非 problem 的 500 → 503 service.unavailable（不泄露内部细节）
        self.stack.center.on("/api/v1/auth/me", lambda req: H.Reply(500, [("Content-Type", "text/plain")], b"boom internal-trace"))
        resp3 = srv.post_mcp({"jsonrpc": "2.0", "id": 3, "method": "ping"}, pat="any-token-0123456789")
        data3 = self.assert_problem(resp3, 503, "service.unavailable")
        self.assertNotIn("boom", json.dumps(data3))
        self.assertNotIn("internal-trace", json.dumps(data3))

        # 200 但缺少合法 user_id → 503 service.unavailable
        self.stack.center.on("/api/v1/auth/me", lambda req: H.json_reply(200, {"username": "x"}))
        resp4 = srv.post_mcp({"jsonrpc": "2.0", "id": 4, "method": "ping"}, pat="any-token-0123456789")
        self.assert_problem(resp4, 503, "service.unavailable")
        H.assert_text_clean(self, srv.logs(), "HTTP MCP 日志")

    def test_center_unreachable_returns_service_unavailable(self):
        dead_port = H.free_port()
        srv = self.start_http(center_url=f"https://127.0.0.1:{dead_port}")
        resp = srv.post_mcp({"jsonrpc": "2.0", "id": 1, "method": "ping"}, pat="any-token-0123456789")
        data = self.assert_problem(resp, 503, "service.unavailable")
        # 不泄露中心 URL / 网络细节
        blob = json.dumps(data, ensure_ascii=False)
        self.assertNotIn(str(dead_port), blob)
        self.assertNotIn("127.0.0.1", blob)
        self.assertNotIn("connection", blob.lower())

    def test_http_mode_ignores_pat_env_and_forbids_pat_file(self):
        # HTTP 模式忽略 FEEDSTOCK_MCP_PAT：无 Authorization 时仍 401
        srv = self.start_http(env={"FEEDSTOCK_MCP_PAT": H.TEST_PAT, "FEEDSTOCK_MCP_PAT_FILE": str(self.stack.pat_file)})
        resp = srv.post_mcp({"jsonrpc": "2.0", "id": 1, "method": "ping"}, pat=None)
        self.assert_problem(resp, 401, "auth.login_required", www_auth=True)

        # 显式 --pat-file 的 HTTP 启动 → 退出码 2
        res = H.run_process(
            H.DEFAULT_BINARY,
            [
                "--transport", "http", "--listen", f"127.0.0.1:{H.free_port()}",
                *self.stack.http_args(), "--pat-file", str(self.stack.pat_file),
            ],
        )
        self.assertEqual(res.code, 2, "HTTP 模式传 --pat-file 应退出 2")
        self.assertIn("--pat-file", res.stderr)


class HTTPVersionOriginTest(HTTPBase):
    def test_protocol_version_header_rules(self):
        srv = self.start_http()
        contract = H.load_contract()
        supported = contract["server"]["protocol_versions"]
        ping = {"jsonrpc": "2.0", "id": 1, "method": "ping"}

        # 非 initialize 缺失版本头 → 400 -32602 + data.supported/requested null
        resp = srv.post_mcp(ping, protocol_version=None)
        data = self.assert_jsonrpc(resp, 400)
        self.assertEqual(data["error"]["code"], -32602)
        self.assertEqual(data["error"]["data"], {"supported": supported, "requested": None})
        self.assertEqual(data["id"], 1)

        # 不支持的版本头 → 400 -32602，data 回显 requested
        for bad in ("2026-07-28", "2025-03-26", "bogus"):
            r = srv.post_mcp(ping, protocol_version=bad)
            d = self.assert_jsonrpc(r, 400)
            self.assertEqual(d["error"]["code"], -32602)
            self.assertEqual(d["error"]["data"]["supported"], supported)
            self.assertEqual(d["error"]["data"]["requested"], bad)

        # 支持的两个版本均可
        for okv in supported:
            r = srv.post_mcp(ping, protocol_version=okv)
            d = self.assert_jsonrpc(r, 200)
            self.assertEqual(d["result"], {})

        # initialize：可省略；若携带则必须属于支持集合；结果版本由 body 协商
        init_body = {
            "jsonrpc": "2.0",
            "id": 2,
            "method": "initialize",
            "params": {"protocolVersion": "2025-06-18", "capabilities": {}, "clientInfo": {"name": "t", "version": "1"}},
        }
        r = srv.post_mcp(init_body, protocol_version="2025-11-25")
        d = self.assert_jsonrpc(r, 200)
        self.assertEqual(d["result"]["protocolVersion"], "2025-06-18", "initialize 结果版本应按 body 协商")
        r = srv.post_mcp(init_body, protocol_version="2026-07-28")
        d = self.assert_jsonrpc(r, 400)
        self.assertEqual(d["error"]["code"], -32602)
        self.assertEqual(d["error"]["data"]["requested"], "2026-07-28")

        # 通知同样需要版本头
        note = {"jsonrpc": "2.0", "method": "notifications/initialized"}
        r = srv.post_mcp(note, protocol_version=None)
        d = self.assert_jsonrpc(r, 400)
        self.assertEqual(d["error"]["code"], -32602)
        self.assertEqual(d["id"], None)

    def test_origin_rules(self):
        # 默认拒绝任何带 Origin 的请求；Origin 先于鉴权
        srv = self.start_http()
        ping = {"jsonrpc": "2.0", "id": 1, "method": "ping"}
        for origin in ("https://evil.example", "null", "http://127.0.0.1:3000"):
            resp = srv.post_mcp(ping, pat=None, extra_headers=[("Origin", origin)])
            self.assert_problem(resp, 403, "mcp.origin_forbidden")
            self.assertIsNone(resp.header("www-authenticate"))
            self.assertNotIn("access-control-allow-origin", resp.header_names())
        self.assertEqual(self.stack.center.requests_for("/api/v1/auth/me"), [], "Origin 拒绝应发生在鉴权之前")
        # 重复 Origin 头 → 拒绝
        resp = srv.post_mcp(
            ping,
            extra_headers=[("Origin", "https://allowed.example"), ("Origin", "https://allowed.example")],
        )
        self.assert_problem(resp, 403, "mcp.origin_forbidden")

        # 允许列表：scheme/host 大小写不敏感、端口精确、忽略末尾 /；可重复
        srv2 = self.start_http(extra_args=["--allowed-origin", "https://allowed.example", "--allowed-origin=https://other.example:8443"])
        cases = [
            ("https://allowed.example", 200),
            ("HTTPS://Allowed.Example", 200),
            ("https://allowed.example/", 200),
            ("https://allowed.example:443", 403),
            ("http://allowed.example", 403),
            ("https://allowed.example/path", 403),
            ("https://other.example:8443", 200),
            ("https://other.example", 403),
            ("https://not-allowed.example", 403),
        ]
        for origin, status in cases:
            resp = srv2.post_mcp(ping, extra_headers=[("Origin", origin)])
            self.assertEqual(resp.status, status, f"Origin {origin!r} 期望 {status}，实际 {resp.status}")
            if status == 200:
                self.assert_jsonrpc(resp)
            else:
                self.assert_problem(resp, 403, "mcp.origin_forbidden")

        # 环境变量 FEEDSTOCK_MCP_ALLOWED_ORIGINS（逗号分隔）
        srv3 = self.start_http(env={"FEEDSTOCK_MCP_ALLOWED_ORIGINS": "https://env-allowed.example, https://env-two.example"})
        ok = srv3.post_mcp(ping, extra_headers=[("Origin", "https://env-two.example")])
        self.assert_jsonrpc(ok)
        bad = srv3.post_mcp(ping, extra_headers=[("Origin", "https://env-other.example")])
        self.assert_problem(bad, 403, "mcp.origin_forbidden")


class HTTPTransportRulesTest(HTTPBase):
    def test_path_and_method_rules(self):
        srv = self.start_http()
        # 路径不是 /mcp（先于方法检查）→ 404 resource.not_found
        for method in ("GET", "POST", "DELETE"):
            r = srv.request(method, "/mcp/", headers=[("Accept", "application/json")])
            self.assertEqual(r.status, 404, f"{method} /mcp/ 应 404")
            self.assert_problem(r, 404, "resource.not_found")
        r = srv.request("POST", "/other", headers=[("Accept", "application/json")])
        self.assert_problem(r, 404, "resource.not_found")

        # 非 POST → 405 + Allow: POST + mcp.method_not_allowed；无 CORS
        for method in ("GET", "DELETE", "OPTIONS", "PUT"):
            r = srv.request(method, "/mcp")
            self.assertEqual(r.status, 405, f"{method} /mcp 应 405")
            self.assert_problem(r, 405, "mcp.method_not_allowed")
            self.assertEqual(r.header("allow"), "POST")
            for h in r.header_names():
                self.assertFalse(h.startswith("access-control-"), f"不得返回 CORS 头 {h}")

    def test_media_type_accept_encoding_and_order(self):
        srv = self.start_http()
        body = json.dumps({"jsonrpc": "2.0", "id": 1, "method": "ping"}).encode()
        base = [("Authorization", "Bearer " + H.TEST_PAT), ("MCP-Protocol-Version", "2025-11-25")]
        # 缺 Content-Type / 错 Content-Type → 415；即使无 Authorization（顺序：媒体类型先于鉴权）
        for ctype in (None, "text/plain", "application/x-www-form-urlencoded", "application/json; charset=latin-1"):
            headers = [("Accept", "application/json"), *base]
            if ctype is not None:
                headers.insert(0, ("Content-Type", ctype))
            r = self.raw_post(srv, body, headers)
            self.assert_problem(r, 415, "mcp.unsupported_media_type")
        r = self.raw_post(srv, body, [("Content-Type", "text/plain"), ("Accept", "application/json")])
        self.assert_problem(r, 415, "mcp.unsupported_media_type")
        self.assertEqual(self.stack.center.requests_for("/api/v1/auth/me"), [], "媒体类型错误应发生在鉴权之前")
        # charset=utf-8 接受
        r = self.raw_post(srv, body, [("Content-Type", "application/json; charset=utf-8"), ("Accept", "application/json"), *base])
        self.assert_jsonrpc(r)

        # Accept 不可接受 → 406（缺失、仅 SSE、q=0、非法 q）
        cases = [
            None,
            "text/event-stream",
            "text/html",
            "application/json;q=0",
            "application/*;q=0",
            "application/json;q=0, */*;q=0",
        ]
        for accept in cases:
            headers = [("Content-Type", "application/json"), *base]
            if accept is not None:
                headers.append(("Accept", accept))
            r = self.raw_post(srv, body, headers)
            self.assert_problem(r, 406, "mcp.not_acceptable")
        # 可接受：application/json、SSE+JSON、*/*、application/*、q>0；最具体匹配优先（app/json q=1 优于 */* q=0）
        for accept in (
            "application/json",
            "application/json, text/event-stream",
            "*/*",
            "application/*",
            "text/event-stream, application/json;q=0.5",
            "application/json, */*;q=0",
        ):
            r = self.raw_post(srv, body, [("Content-Type", "application/json"), ("Accept", accept), *base])
            self.assert_jsonrpc(r)

        # Content-Encoding 非 identity → 415；identity 接受
        r = self.raw_post(
            srv,
            body,
            [("Content-Type", "application/json"), ("Accept", "application/json"), ("Content-Encoding", "gzip"), *base],
        )
        self.assert_problem(r, 415, "mcp.unsupported_media_type")
        r = self.raw_post(
            srv,
            body,
            [("Content-Type", "application/json"), ("Accept", "application/json"), ("Content-Encoding", "identity"), *base],
        )
        self.assert_jsonrpc(r)

    def test_body_limits_and_malformed_requests(self):
        srv = self.start_http()
        # 超过 1 MiB（Content-Length）→ 413，且在鉴权前
        big = b'{"jsonrpc":"2.0","id":1,"method":"ping","params":{"pad":"' + b"x" * (1024 * 1024) + b'"}}'
        r = self.raw_post(srv, big, [("Content-Type", "application/json"), ("Accept", "application/json")])
        self.assert_problem(r, 413, "mcp.request_too_large")
        self.assertEqual(self.stack.center.requests_for("/api/v1/auth/me"), [], "超限检查应发生在鉴权之前")

        base = [("Content-Type", "application/json"), ("Accept", "application/json"), ("Authorization", "Bearer " + H.TEST_PAT), ("MCP-Protocol-Version", "2025-11-25")]
        # 分块读取超限 → 413
        r = self.raw_post(srv, big, base, chunked=True)
        self.assert_problem(r, 413, "mcp.request_too_large")

        # 非法 JSON / 非法 UTF-8 → 400 -32700 id null（解析先于版本头校验）
        r = self.raw_post(srv, b"{oops", [("Content-Type", "application/json"), ("Accept", "application/json"), ("Authorization", "Bearer " + H.TEST_PAT)])
        d = self.assert_jsonrpc(r, 400)
        self.assertEqual(d["error"]["code"], -32700)
        self.assertIsNone(d["id"])
        r = self.raw_post(srv, b"\xff\xfe\xfd", [("Content-Type", "application/json"), ("Accept", "application/json"), ("Authorization", "Bearer " + H.TEST_PAT)])
        d = self.assert_jsonrpc(r, 400)
        self.assertEqual(d["error"]["code"], -32700)
        self.assertIsNone(d["id"])

        # 批处理数组 / 非法信封 → 400 -32600
        r = self.raw_post(srv, b'[{"jsonrpc":"2.0","id":1,"method":"ping"}]', base)
        d = self.assert_jsonrpc(r, 400)
        self.assertEqual(d["error"]["code"], -32600)
        self.assertIsNone(d["id"])
        for raw, expect_id in (
            (b'{"jsonrpc":"2.0","id":true,"method":"ping"}', None),
            (b'{"jsonrpc":"2.0","id":5,"method":""}', 5),
            (b'{"id":6,"method":"ping"}', 6),
        ):
            r = self.raw_post(srv, raw, base)
            d = self.assert_jsonrpc(r, 400)
            self.assertEqual(d["error"]["code"], -32600, f"{raw!r} 应 -32600")
            self.assertEqual(d["id"], expect_id, f"{raw!r} 的 id 回显不符")

        # 非法信封先于版本头：缺版本的非法 JSON 仍是 -32700
        r = self.raw_post(srv, b"not-json", [("Content-Type", "application/json"), ("Accept", "application/json"), ("Authorization", "Bearer " + H.TEST_PAT)])
        d = self.assert_jsonrpc(r, 400)
        self.assertEqual(d["error"]["code"], -32700)

        # 合法信封但缺版本头 → 400 -32602
        r = self.raw_post(srv, b'{"jsonrpc":"2.0","id":7,"method":"ping"}', [("Content-Type", "application/json"), ("Accept", "application/json"), ("Authorization", "Bearer " + H.TEST_PAT)])
        d = self.assert_jsonrpc(r, 400)
        self.assertEqual(d["error"]["code"], -32602)
        self.assertEqual(d["id"], 7)

        # 其余响应仍带 X-Request-Id/no-store；日志不泄露 PAT/原文
        for resp in (r,):
            self.assertTrue(resp.header("x-request-id"))
            self.assertEqual(resp.header("cache-control"), "no-store")
        H.assert_text_clean(self, srv.logs(), "HTTP MCP 日志")


class HTTPTLSAndLoopbackTest(HTTPBase):
    def test_non_loopback_requires_tls_cert_and_key(self):
        port = H.free_port()
        base = ["--transport", "http", "--listen", f"0.0.0.0:{port}", *self.stack.http_args()]
        cases = {
            "无证书": base,
            "仅证书": [*base, "--tls-cert", str(self.stack.pki.server_cert)],
            "仅私钥": [*base, "--tls-key", str(self.stack.pki.server_key)],
            "证书私钥不匹配": [*base, "--tls-cert", str(self.stack.pki.ca_cert), "--tls-key", str(self.stack.pki.server_key)],
        }
        for label, argv in cases.items():
            res = H.run_process(H.DEFAULT_BINARY, argv, timeout=15)
            self.assertEqual(res.code, 2, f"{label}: 非回环监听配置错误应退出 2，实际 {res.code}")
            self.assertEqual(res.stdout, "")
            self.assertTrue(res.stderr.strip())
            H.assert_text_clean(self, res.stderr, f"{label} stderr")
        # 非法 listen 端口
        for listen in ("127.0.0.1:0", "127.0.0.1:70000", "not-a-host-port"):
            res = H.run_process(H.DEFAULT_BINARY, ["--transport", "http", "--listen", listen, *self.stack.http_args()], timeout=15)
            self.assertEqual(res.code, 2, f"--listen {listen!r} 应退出 2")

        # 回环监听也必须成对提供证书/私钥
        port2 = H.free_port()
        base_loop = ["--transport", "http", "--listen", f"127.0.0.1:{port2}", *self.stack.http_args()]
        for label, extra in (
            ("仅证书", ["--tls-cert", str(self.stack.pki.server_cert)]),
            ("仅私钥", ["--tls-key", str(self.stack.pki.server_key)]),
        ):
            res = H.run_process(H.DEFAULT_BINARY, [*base_loop, *extra], timeout=15)
            self.assertEqual(res.code, 2, f"回环 {label} 应退出 2")
        # 非法 allowed-origin（含路径/userinfo/query）→ 2
        for origin in ("https://x/path", "https://u:p@x", "https://x?q=1", "not-an-origin"):
            res = H.run_process(H.DEFAULT_BINARY, [*base_loop, "--allowed-origin", origin], timeout=15)
            self.assertEqual(res.code, 2, f"非法 --allowed-origin {origin!r} 应退出 2")
        self.assertEqual(self.stack.center.requests, [], "配置错误不得访问中心")

    def test_listen_failure_exits_1(self):
        # 端口被占用 → 运行期致命错误退出码 1（不是配置错误 2）
        import socket

        s = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        s.bind(("127.0.0.1", 0))
        s.listen(1)
        port = s.getsockname()[1]
        try:
            res = H.run_process(
                H.DEFAULT_BINARY,
                ["--transport", "http", "--listen", f"127.0.0.1:{port}", *self.stack.http_args()],
                timeout=15,
            )
        finally:
            s.close()
        self.assertEqual(res.code, 1, "监听失败应以运行期错误退出 1")
        self.assertEqual(res.stdout, "")
        self.assertIn("http_listen_failed", res.stderr)
        H.assert_text_clean(self, res.stderr, "监听失败 stderr")

    def test_non_loopback_with_tls_serves_https(self):
        port = H.free_port()
        srv = H.MCPHTTP(
            H.DEFAULT_BINARY,
            self.stack.http_args(["--tls-cert", str(self.stack.pki.server_cert), "--tls-key", str(self.stack.pki.server_key)]),
            host="127.0.0.1",
            listen_host="0.0.0.0",
            port=port,
            use_tls=True,
            ca_file=self.stack.ca_file,
            log_dir=self.logs_dir / "tls-any",
        )
        srv.start()
        self.servers.append(srv)
        # HTTPS 可用
        get = srv.request("GET", "/mcp")
        self.assertEqual(get.status, 405)
        init = srv.post_mcp(
            {
                "jsonrpc": "2.0",
                "id": 1,
                "method": "initialize",
                "params": {"protocolVersion": "2025-11-25", "capabilities": {}, "clientInfo": {"name": "t", "version": "1"}},
            },
            protocol_version=None,
        )
        self.assert_jsonrpc(init)
        # 明文 HTTP 不应得到正常 MCP 响应（TLS 端口拒绝明文；Go 可能返回明文 400 而非 TLS 错误）
        try:
            plain = H.http_call("127.0.0.1", port, "GET", "/mcp", tls=False, timeout=3)
        except Exception:  # noqa: BLE001 - 连接被拒绝/协议错误都属于预期拒绝
            plain = None
        if plain is not None:
            self.assertGreaterEqual(plain.status, 400, "TLS 端口不应接受明文 MCP 请求")
            self.assertNotIn("application/json", plain.header("content-type", "") or "")
        H.assert_text_clean(self, srv.logs(), "TLS MCP 日志")

    def test_loopback_plain_and_loopback_tls(self):
        # 回环默认明文 HTTP
        srv = self.start_http()
        resp = srv.post_mcp({"jsonrpc": "2.0", "id": 1, "method": "ping"})
        self.assert_jsonrpc(resp)

        # localhost 视为回环，可省略 TLS
        srv2 = self.start_http(host="localhost", listen_host="localhost")
        resp2 = srv2.post_mcp({"jsonrpc": "2.0", "id": 1, "method": "ping"})
        self.assert_jsonrpc(resp2)

        # 回环 + 证书/私钥 → 以 HTTPS 提供服务
        srv3 = self.start_http(
            extra_args=["--tls-cert", str(self.stack.pki.server_cert), "--tls-key", str(self.stack.pki.server_key)],
            use_tls=True,
        )
        resp3 = srv3.post_mcp({"jsonrpc": "2.0", "id": 1, "method": "ping"})
        self.assert_jsonrpc(resp3)
        try:
            plain = H.http_call("127.0.0.1", srv3.port, "GET", "/mcp", tls=False, timeout=3)
        except Exception:  # noqa: BLE001 - 连接被拒绝/协议错误都属于预期拒绝
            plain = None
        if plain is not None:
            self.assertGreaterEqual(plain.status, 400, "回环 TLS 端口不应接受明文 MCP 请求")

    def test_proxy_env_is_ignored(self):
        dead = "http://127.0.0.1:9"
        env = {"HTTP_PROXY": dead, "HTTPS_PROXY": dead, "ALL_PROXY": dead, "NO_PROXY": ""}
        srv = self.start_http(env=env)
        resp = srv.post_mcp({"jsonrpc": "2.0", "id": 1, "method": "ping"})
        self.assert_jsonrpc(resp)
        H.assert_text_clean(self, srv.logs(), "HTTP MCP 日志")


if __name__ == "__main__":
    unittest.main()
