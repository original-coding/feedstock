"""工具行为测试（真实构建的二进制 + fake 中心）：检索/详情/申请访问。

覆盖：检索过滤与分页参数映射、诊断参数拒绝、项目详情、以当前用户申请访问（pending）、
不存在/不可见资源安全错误、不泄露/不接受角色或越权参数、结果溯源字段与错误映射。
"""
from __future__ import annotations

import json
import shutil
import tempfile
import unittest
from pathlib import Path

import harness as H


class ToolsBase(unittest.TestCase):
    def setUp(self):
        H.require_binary()
        self.tmp = Path(tempfile.mkdtemp(prefix="mcp-tools-"))
        self.stack = H.FakeStack(self.tmp)
        self.procs: list[H.MCPStdio] = []
        self.servers: list[H.MCPHTTP] = []
        self._req_id = 100
        self.contract = H.load_contract()
        self.install_default_routes()
        self.addCleanup(shutil.rmtree, self.tmp, ignore_errors=True)
        self.addCleanup(self.stack.close)

    def tearDown(self):
        for p in self.procs:
            try:
                p.close()
            except Exception:  # noqa: BLE001
                p.kill()
        for s in self.servers:
            try:
                s.stop()
            except Exception:  # noqa: BLE001
                pass

    def install_default_routes(self) -> None:
        self.stack.center.on("/api/v1/search", lambda req: H.json_reply(200, H.search_page()))
        self.stack.center.on("/api/v1/projects/detail", lambda req: H.json_reply(200, H.project_detail()))

        def grants_create(req):
            body = req.json()
            res = body["resources"][0]
            subj = body["subject"]
            g = H.grant_obj(
                resource_type=res["type"],
                resource_id=res["id"],
                subject_id=subj["id"],
                action=body["action"],
                state="pending",
                purpose=body["purpose"],
                extra={"internal_debug": "must-not-be-forwarded"},
            )
            return H.json_reply(201, g)

        self.stack.center.on("/api/v1/grants/create", grants_create)

    def start_stdio(self, *, center_url: str | None = None, extra_args: list[str] | None = None, env: dict[str, str] | None = None) -> H.MCPStdio:
        args = self.stack.stdio_args(extra_args or [])
        if center_url is not None:
            args[args.index("--center-url") + 1] = center_url
        p = H.MCPStdio(H.DEFAULT_BINARY, args, env=env).start()
        self.procs.append(p)
        p.initialize(req_id=1)
        return p

    def start_http(self, extra_args: list[str] | None = None, env: dict[str, str] | None = None) -> H.MCPHTTP:
        srv = H.MCPHTTP(
            H.DEFAULT_BINARY,
            self.stack.http_args(extra_args or []),
            host="127.0.0.1",
            listen_host="127.0.0.1",
            ca_file=self.stack.ca_file,
            env=env,
            log_dir=self.tmp / "logs" / f"http-{len(self.servers)}",
        )
        srv.start()
        self.servers.append(srv)
        return srv

    def next_id(self) -> int:
        self._req_id += 1
        return self._req_id

    def call_tool(self, proc: H.MCPStdio, tool: str, args: dict, timeout: float = 15.0) -> dict:
        resp = proc.call_tool(tool, args, req_id=self.next_id(), timeout=timeout)
        self.assertNotIn("error", resp, f"{tool} 不应返回 JSON-RPC error: {resp!r}")
        return resp["result"]

    def call_ok(self, proc: H.MCPStdio, tool: str, args: dict) -> tuple[dict, dict]:
        result = self.call_tool(proc, tool, args)
        structured = H.validate_tool_success(result, tool, self.contract)
        return structured, result

    def call_err(self, proc: H.MCPStdio, tool: str, args: dict, code: str) -> dict:
        result = self.call_tool(proc, tool, args)
        return H.assert_tool_error(self, result, self.contract, code=code)


class SearchToolsTest(ToolsBase):
    def test_search_filter_and_pagination_mapping(self):
        proc = self.start_stdio()
        self.stack.center.clear_requests()
        q_marker = "季度 回款 UNIQUE-Q-MARKER-91"
        args = {
            "q": "  " + q_marker + "  ",
            "search_mode": "semantic",
            "connector_id": H.CONNECTOR_ID.upper(),
            "tags": ["财务", "年度报告", "财务", "  保留空格  "],
            "classification": "L2",
            "project_name": "2026 年度经营分析",
            "path": "reports/2026",
            "updated_from": "2026-12-18T16:30:00+08:00",
            "updated_to": "2026-12-18T17:00:00.123456789+08:00",
            "access_status": "granted",
            "top_k": 5,
            "page": 1,
        }
        result = self.call_tool(proc, "feedstock_search_projects", args)
        structured = H.validate_tool_success(result, "feedstock_search_projects", self.contract)

        reqs = self.stack.center.requests_for("/api/v1/search")
        self.assertEqual(len(reqs), 1, "一次工具调用应对应一次中心检索")
        req = reqs[0]
        qmap = req.query_map()
        self.assertEqual(req.header("authorization"), "Bearer " + H.TEST_PAT)
        self.assertEqual(req.header("x-request-id"), structured["request_id"], "中心请求 X-Request-Id 应与结果 request_id 一致")
        self.assertEqual(req.body, b"", "检索应使用无请求体 POST")
        self.assertEqual(qmap.get("q"), q_marker, "q 应去首尾空白后发送")
        self.assertEqual(qmap.get("search_mode"), "semantic")
        self.assertEqual(qmap.get("connector_id"), H.CONNECTOR_ID.lower(), "UUID 应归一为小写")
        self.assertEqual(req.query_all("tag"), ["财务", "年度报告", "  保留空格  "], "tags 应按顺序去重并作为重复 tag 参数发送")
        self.assertEqual(qmap.get("classification"), "L2")
        self.assertEqual(qmap.get("project_name"), "2026 年度经营分析")
        self.assertEqual(qmap.get("path"), "reports/2026")
        self.assertEqual(qmap.get("updated_from"), "2026-12-18T08:30:00Z", "updated_from 应归一为 UTC")
        self.assertEqual(qmap.get("updated_to"), "2026-12-18T09:00:00.123456789Z", "updated_to 应归一为 UTC 并保留小数秒")
        self.assertEqual(qmap.get("access_status"), "granted")
        self.assertEqual(qmap.get("top_k"), "5", "page=1 应发送 top_k")
        self.assertNotIn("page", qmap, "page=1 不应发送 page")
        self.assertNotIn("page_size", qmap, "page=1 不应发送 page_size")

        # 第 2 页：发送 page + page_size，不发送 top_k
        self.call_ok(proc, "feedstock_search_projects", {"q": "x", "top_k": 7, "page": 2})
        q2 = self.stack.center.requests_for("/api/v1/search")[-1].query_map()
        self.assertEqual(q2.get("page"), "2")
        self.assertEqual(q2.get("page_size"), "7")
        self.assertNotIn("top_k", q2)

        # 默认值：仅 top_k=10；无 q 时不发送 q/search_mode
        self.call_ok(proc, "feedstock_search_projects", {})
        q3 = self.stack.center.requests_for("/api/v1/search")[-1].query_map()
        self.assertEqual(q3, {"top_k": "10"}, "无参数检索只应发送 top_k=10")
        self.call_ok(proc, "feedstock_search_projects", {"q": "   ", "search_mode": "semantic", "page": 1})
        q4 = self.stack.center.requests_for("/api/v1/search")[-1].query_map()
        self.assertEqual(q4, {"top_k": "10"}, "q 去空白为空时不发送 q/search_mode；page=1 等价省略")

        # q 生效时才发送 search_mode
        self.call_ok(proc, "feedstock_search_projects", {"q": "收入"})
        q5 = self.stack.center.requests_for("/api/v1/search")[-1].query_map()
        self.assertEqual(q5.get("q"), "收入")
        self.assertEqual(q5.get("search_mode"), "hybrid", "q 生效时默认发送 search_mode=hybrid")

        # 日志不得记录 q / purpose 等敏感查询文本
        self.assertNotIn("UNIQUE-Q-MARKER-91", proc.stderr_text, "日志不得记录查询词 q")
        self.assertNotIn("UNIQUE-Q-MARKER-91", json.dumps(structured, ensure_ascii=False), "检索结果不应回显 q")

    def test_search_result_provenance_and_projection(self):
        card_extra = {"internal_debug": "must-not-leak-card", "rrf_k": 60, "candidate_k": 50}
        mf_extra = {"rrf_score": 0.87, "internal_rank": 1}
        card = H.project_card(
            matched_files=[H.matched_file_obj(extra=mf_extra)],
            extra=card_extra,
        )
        page = H.search_page(items=[card], page=1, page_size=10, total=1)
        page["internal_page_debug"] = "must-not-leak-page"
        self.stack.center.on("/api/v1/search", lambda req: H.json_reply(200, page))
        proc = self.start_stdio()
        structured, result = self.call_ok(proc, "feedstock_search_projects", {"q": "年度报告"})

        blob = json.dumps(structured, ensure_ascii=False)
        for leaked in ("must-not-leak-card", "must-not-leak-page", "internal_debug", "rrf_k", "candidate_k", "rrf_score", "internal_rank"):
            self.assertNotIn(leaked, blob, f"未在 outputSchema 声明的字段不得透传: {leaked}")
        # 溯源字段：连接器、路径、hash、时效/在线、密级/可见性/访问状态
        item = structured["items"][0]
        self.assertEqual(item["connector_id"], H.CONNECTOR_ID)
        self.assertIs(item["connector_online"], True)
        self.assertEqual(item["project_max_classification"], "L1")
        self.assertEqual(item["updated_at"], H.UPDATED_AT)
        self.assertEqual(item["access_summary"], "direct")
        mf = item["matched_files"][0]
        self.assertEqual(mf["file_id"], H.FILE_ID)
        self.assertEqual(mf["path"], "reports/2026/annual-report.md")
        self.assertEqual(mf["content_hash"], H.DEFAULT_HASH)
        self.assertEqual(mf["classification"], "L1")
        self.assertEqual(mf["discoverability"], "public")
        self.assertEqual(mf["access_status"], "direct")
        self.assertEqual(mf["updated_at"], H.UPDATED_AT)
        self.assertEqual(mf["matched_by"], "keyword")
        # content[0].text 与 structuredContent 一致（validate_tool_success 已校验）
        self.assertEqual(structured["schema_version"], "1")
        self.assertRegex(structured["request_id"], r"^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$")
        # 无 q 浏览：matched_files 为空数组、无 matched_by；卡片仍保留项目级溯源
        self.stack.center.on("/api/v1/search", lambda req: H.json_reply(200, H.search_page(items=[H.project_card()])))
        structured2, _ = self.call_ok(proc, "feedstock_search_projects", {})
        self.assertEqual(structured2["items"][0]["matched_files"], [])
        self.assertNotIn("matched_by", json.dumps(structured2))

    def test_search_rejects_diagnostics_and_escalation_params_without_center_calls(self):
        proc = self.start_stdio()
        self.stack.center.clear_requests()
        bad_args = [
            {"rrf_k": 60},
            {"candidate_k": 10},
            {"semantic_min_score": 0.2},
            {"metadata_min_score": 0.2},
            {"lexical_weight": 0.3},
            {"metadata_weight": 0.3},
            {"semantic_weight": 0.4},
            {"page_size": 20},
            {"top_k": 0},
            {"top_k": 201},
            {"page": 0},
            {"page": -1},
            {"q": "x" * 2049},
            {"search_mode": "vector"},
            {"classification": "L3"},
            {"access_status": "manage_grants"},
            {"connector_id": "not-a-uuid"},
            {"connector_id": "00000000-0000-0000-0000-000000000000"},
            {"tags": ["a"] * 129},
            {"tags": [""]},
            {"tags": ["x" * 65]},
            {"tags": ["a\x00b"]},
            {"project_name": ""},
            {"project_name": "x" * 201},
            {"path": ""},
            {"path": "x" * 4097},
            {"updated_from": "2026-12-18 08:30:00"},
            {"updated_from": "2026-12-19T00:00:00Z", "updated_to": "2026-12-18T00:00:00Z"},
            {"role": "admin"},
            {"permissions": ["manage_grants"]},
            {"user_id": H.OTHER_USER_ID},
            {"actor": H.OTHER_USER_ID},
            {"subject": {"type": "user", "id": H.OTHER_USER_ID}},
            {"owner": H.OTHER_USER_ID},
            {"manage_grants": True},
        ]
        for args in bad_args:
            err = self.call_err(proc, "feedstock_search_projects", args, "mcp.invalid_arguments")
            self.assertLessEqual(len(err["message"]), 512)
            self.assertRegex(err["request_id"], r"^[A-Za-z0-9_.-]{1,128}$")
        self.assertEqual(self.stack.center.requests, [], "参数校验失败不得访问中心")

    def test_search_center_error_mapping_and_no_internal_leak(self):
        proc = self.start_stdio()
        # 中心 problem 透传 code/request_id 与安全 detail
        self.stack.center.on(
            "/api/v1/search",
            lambda req: H.problem_reply(
                403,
                "auth.password_change_required",
                request_id="center-search-rid-001",
                detail="A password change is required before using this API.",
                title="Password change required",
            ),
        )
        err = self.call_err(proc, "feedstock_search_projects", {"q": "x"}, "auth.password_change_required")
        self.assertEqual(err["request_id"], "center-search-rid-001")
        self.assertEqual(err["message"], "A password change is required before using this API.")
        # MCP 出站请求携带自己生成的 X-Request-Id；结果里的 request_id 以中心 problem 返回值为准
        self.assertRegex(self.stack.center.requests_for("/api/v1/search")[0].header("x-request-id") or "", r"^[A-Za-z0-9_.-]{1,128}$")

        # 非 problem 500 且带内部 trace → mcp.center_invalid_response，且不泄露原始体
        trace = "UPSTREAM-TRACE-SECRET-9271"
        self.stack.center.on("/api/v1/search", lambda req: H.Reply(500, [("Content-Type", "text/plain")], trace.encode()))
        err = self.call_err(proc, "feedstock_search_projects", {"q": "x"}, "mcp.center_invalid_response")
        self.assertNotIn(trace, json.dumps(err))
        self.assertNotIn(trace, proc.stderr_text)

        # 3xx 不跟随 → mcp.center_invalid_response，且不会请求 Location
        self.stack.center.on("/api/v1/search", lambda req: H.Reply(302, [("Location", "/api/v1/search-redirected")], b""))
        self.stack.center.on("/api/v1/search-redirected", lambda req: H.json_reply(200, H.search_page()))
        err = self.call_err(proc, "feedstock_search_projects", {"q": "x"}, "mcp.center_invalid_response")
        self.assertEqual(self.stack.center.requests_for("/api/v1/search-redirected"), [], "不得跟随中心重定向")
        self.assertTrue(err["request_id"])

        # 200 非法 JSON / 版本不支持 / 缺字段 → mcp.center_invalid_response
        for handler in (
            lambda req: H.Reply(200, [("Content-Type", "application/json")], b"{bad-json"),
            lambda req: H.json_reply(200, {**H.search_page(), "schema_version": "2"}),
            lambda req: H.json_reply(200, {"schema_version": "1", "items": [], "page": 1, "page_size": 10}),
            lambda req: H.json_reply(200, {**H.search_page(), "items": [{"project_id": H.PROJECT_ID}]}),
        ):
            self.stack.center.on("/api/v1/search", handler)
            self.call_err(proc, "feedstock_search_projects", {"q": "x"}, "mcp.center_invalid_response")

        H.assert_text_clean(self, proc.stderr_text, "stdio stderr")
        H.assert_text_clean(self, proc.stdout_bytes.decode("utf-8", "replace"), "stdio stdout")

    def test_search_center_unreachable(self):
        dead = H.free_port()
        proc = self.start_stdio(center_url=f"https://127.0.0.1:{dead}")
        err = self.call_err(proc, "feedstock_search_projects", {"q": "x"}, "mcp.center_unreachable")
        self.assertNotIn(str(dead), err["message"])
        self.assertNotIn("127.0.0.1", err["message"])
        self.assertRegex(err["request_id"], r"^[A-Za-z0-9_.-]{1,128}$")


class GetProjectToolsTest(ToolsBase):
    def test_get_project_mapping_projection_and_provenance(self):
        files = [
            H.file_obj(file_id=H.FILE_ID, path="reports/2026/annual-report.md", classification="L1", access_status="direct"),
            H.file_obj(
                file_id=H.OTHER_FILE_ID,
                path="reports/2026/board-minutes.md",
                classification="L2",
                discoverability="restricted",
                access_status="pending",
                content_hash=H.sha256_hex(b"minutes"),
                extra={"internal_file_note": "must-not-leak-file"},
            ),
        ]
        detail = H.project_detail(
            files=files,
            discoverability="restricted",
            project_max_classification="L2",
            connector_online=False,
            extra={"internal_project_note": "must-not-leak-project", "grant_count": 9},
        )
        self.stack.center.on("/api/v1/projects/detail", lambda req: H.json_reply(200, detail))
        proc = self.start_stdio()
        structured, _ = self.call_ok(proc, "feedstock_get_project", {"project_id": H.PROJECT_ID.upper()})

        reqs = self.stack.center.requests_for("/api/v1/projects/detail")
        self.assertEqual(len(reqs), 1)
        self.assertEqual(reqs[0].query_map().get("project_id"), H.PROJECT_ID.lower(), "project_id 应归一为小写")
        self.assertEqual(reqs[0].body, b"")
        self.assertEqual(structured["project_id"], H.PROJECT_ID)
        self.assertEqual(structured["connector_id"], H.CONNECTOR_ID)
        self.assertEqual(structured["project_max_classification"], "L2")
        self.assertEqual(structured["discoverability"], "restricted")
        self.assertIs(structured["connector_online"], False)
        self.assertEqual(structured["updated_at"], H.UPDATED_AT)
        self.assertEqual([f["file_id"] for f in structured["files"]], [H.FILE_ID, H.OTHER_FILE_ID])
        f2 = structured["files"][1]
        self.assertEqual(f2["path"], "reports/2026/board-minutes.md")
        self.assertEqual(f2["content_hash"], H.sha256_hex(b"minutes"))
        self.assertEqual(f2["access_status"], "pending")
        self.assertEqual(f2["discoverability"], "restricted")
        blob = json.dumps(structured, ensure_ascii=False)
        for leaked in ("must-not-leak-project", "must-not-leak-file", "internal_project_note", "internal_file_note", "grant_count"):
            self.assertNotIn(leaked, blob, f"未声明字段不得透传: {leaked}")
        self.assertEqual(structured["schema_version"], "1")
        self.assertEqual(structured["request_id"], reqs[0].header("x-request-id"))

    def test_get_project_not_found_and_invisibility_are_safe(self):
        detail = "The resource does not exist or is not visible to the caller."
        self.stack.center.on(
            "/api/v1/projects/detail",
            lambda req: H.problem_reply(404, "resource.not_found", request_id="center-proj-rid-9", detail=detail),
        )
        proc = self.start_stdio()
        err = self.call_err(proc, "feedstock_get_project", {"project_id": H.OTHER_PROJECT_ID}, "resource.not_found")
        self.assertEqual(err["message"], detail)
        self.assertEqual(err["request_id"], "center-proj-rid-9")
        self.assertNotIn(H.OTHER_PROJECT_ID, err["message"], "错误消息不得回显资源 ID")
        # 参数错误不访问中心
        self.stack.center.clear_requests()
        for args in (
            {},
            {"project_id": "bad"},
            {"project_id": "00000000-0000-0000-0000-000000000000"},
            {"project_id": H.PROJECT_ID, "role": "admin"},
            {"project_id": H.PROJECT_ID, "permissions": ["view"]},
            {"project_id": H.PROJECT_ID, "user_id": H.OTHER_USER_ID},
            {"project_id": H.PROJECT_ID, "manage_grants": True},
        ):
            self.call_err(proc, "feedstock_get_project", args, "mcp.invalid_arguments")
        self.assertEqual(self.stack.center.requests, [])


class RequestAccessToolsTest(ToolsBase):
    def test_request_access_pending_for_current_user_and_mapping(self):
        proc = self.start_stdio()
        self.stack.center.clear_requests()
        purpose_marker = "用于复盘年度重点客户案例 UNIQUE-PURPOSE-55"
        structured, _ = self.call_ok(
            proc,
            "feedstock_request_access",
            {
                "resource_type": "file",
                "resource_id": H.FILE_ID.upper(),
                "action": "fetch_raw",
                "purpose": purpose_marker,
                "expires_in_days": 30,
            },
        )
        reqs = self.stack.center.requests
        self.assertEqual([r.path for r in reqs], ["/api/v1/auth/me", "/api/v1/grants/create"], "stdio 申请应先取当前用户再提交申请")
        me_req, grant_req = reqs
        rid = structured["request_id"]
        for r in reqs:
            self.assertEqual(r.header("authorization"), "Bearer " + H.TEST_PAT)
            self.assertEqual(r.header("x-request-id"), rid, "申请链路应传递同一 request_id")
        body = grant_req.json()
        self.assertEqual(
            body,
            {
                "resources": [{"type": "file", "id": H.FILE_ID}],
                "subject": {"type": "user", "id": H.USER_ID},
                "action": "fetch_raw",
                "purpose": purpose_marker,
                "expires_in_days": 30,
            },
            "申请请求应以当前用户为受益人、归一 UUID、仅含契约字段",
        )
        self.assertEqual(grant_req.header("content-type"), "application/json")
        # 结果：pending 状态、当前用户 subject、资源/动作/用途、时间与溯源
        self.assertEqual(structured["state"], "pending")
        self.assertEqual(structured["subject"], {"type": "user", "id": H.USER_ID})
        self.assertEqual(structured["resources"], [{"type": "file", "id": H.FILE_ID}])
        self.assertEqual(structured["action"], "fetch_raw")
        self.assertEqual(structured["purpose"], purpose_marker)
        self.assertEqual(structured["created_at"], H.UPDATED_AT)
        self.assertEqual(structured["expires_at"], H.EXPIRES_AT)
        self.assertEqual(structured["grant_id"], H.GRANT_ID)
        self.assertNotIn("internal_debug", structured)
        self.assertEqual(structured["schema_version"], "1")
        self.assertEqual(structured["request_id"], rid)
        # 日志不得记录 purpose
        self.assertNotIn("UNIQUE-PURPOSE-55", proc.stderr_text, "日志不得记录 purpose")

        # 未提供 expires_in_days 时不发送该字段（由中心按默认 90 天处理）
        self.stack.center.clear_requests()
        self.call_ok(proc, "feedstock_request_access", {"resource_type": "project", "resource_id": H.PROJECT_ID, "action": "view", "purpose": "查阅项目"})
        body2 = self.stack.center.requests_for("/api/v1/grants/create")[0].json()
        self.assertNotIn("expires_in_days", body2, "未提供 expires_in_days 时不得发送该字段")
        self.assertEqual(body2["resources"], [{"type": "project", "id": H.PROJECT_ID}])
        self.assertEqual(body2["subject"], {"type": "user", "id": H.USER_ID})
        self.assertEqual(body2["action"], "view")

    def test_request_access_accepts_center_200_compat(self):
        # 中心 200 + 合法 Grant 同样接受（契约 6.3 兼容路径）
        def handler(req):
            body = req.json()
            res = body["resources"][0]
            return H.json_reply(
                200,
                H.grant_obj(resource_type=res["type"], resource_id=res["id"], subject_id=body["subject"]["id"], action=body["action"], purpose=body["purpose"]),
            )

        self.stack.center.on("/api/v1/grants/create", handler)
        proc = self.start_stdio()
        structured, _ = self.call_ok(proc, "feedstock_request_access", {"resource_type": "file", "resource_id": H.FILE_ID, "action": "fetch_raw", "purpose": "x"})
        self.assertEqual(structured["state"], "pending")

    def test_request_access_rejects_impersonation_and_escalation(self):
        proc = self.start_stdio()
        self.stack.center.clear_requests()
        base = {"resource_type": "file", "resource_id": H.FILE_ID, "action": "fetch_raw", "purpose": "x"}
        bad = [
            {**base, "action": "manage_grants"},
            {**base, "resource_type": "group"},
            {**base, "subject": {"type": "user", "id": H.OTHER_USER_ID}},
            {**base, "user_id": H.OTHER_USER_ID},
            {**base, "actor": H.OTHER_USER_ID},
            {**base, "on_behalf_of": H.OTHER_USER_ID},
            {**base, "owner": H.OTHER_USER_ID},
            {**base, "role": "admin"},
            {**base, "permissions": ["manage_grants"]},
            {**base, "manage_grants": True},
            {**base, "resources": [{"type": "file", "id": H.FILE_ID}]},
            {**base, "grant_id": H.GRANT_ID},
            {**base, "purpose": "   "},
            {**base, "purpose": "x" * 1025},
            {**base, "resource_id": "bad"},
            {**base, "expires_in_days": 3651},
        ]
        for args in bad:
            self.call_err(proc, "feedstock_request_access", args, "mcp.invalid_arguments")
        self.assertEqual(self.stack.center.requests, [], "越权/非法参数不得访问中心")
        # 日志不含敏感参数值
        self.assertNotIn(H.OTHER_USER_ID, proc.stderr_text)

    def test_request_access_center_error_and_mismatch_mapping(self):
        proc = self.start_stdio()
        # 所有者自申：中心 422 validation.failed 透传
        self.stack.center.on(
            "/api/v1/grants/create",
            lambda req: H.problem_reply(422, "validation.failed", request_id="center-grant-rid-1", detail="The owner does not need a grant for their own resources."),
        )
        err = self.call_err(
            proc,
            "feedstock_request_access",
            {"resource_type": "project", "resource_id": H.PROJECT_ID, "action": "view", "purpose": "x"},
            "validation.failed",
        )
        self.assertEqual(err["request_id"], "center-grant-rid-1")
        self.assertEqual(err["message"], "The owner does not need a grant for their own resources.")

        # 中心返回的 beneficiary 不是当前用户 → mcp.center_invalid_response（防御性校验）
        def wrong_subject(req):
            body = req.json()
            res = body["resources"][0]
            return H.json_reply(
                201,
                H.grant_obj(
                    resource_type=res["type"], resource_id=res["id"], subject_id=H.OTHER_USER_ID, action=body["action"], purpose=body["purpose"]
                ),
            )

        self.stack.center.on("/api/v1/grants/create", wrong_subject)
        self.call_err(proc, "feedstock_request_access", {"resource_type": "file", "resource_id": H.FILE_ID, "action": "fetch_raw", "purpose": "x"}, "mcp.center_invalid_response")

        # 中心返回的动作/资源不一致 → mcp.center_invalid_response
        def wrong_action(req):
            body = req.json()
            res = body["resources"][0]
            return H.json_reply(
                201,
                H.grant_obj(resource_type=res["type"], resource_id=res["id"], subject_id=body["subject"]["id"], action="view", purpose=body["purpose"]),
            )

        self.stack.center.on("/api/v1/grants/create", wrong_action)
        self.call_err(proc, "feedstock_request_access", {"resource_type": "file", "resource_id": H.FILE_ID, "action": "fetch_raw", "purpose": "x"}, "mcp.center_invalid_response")

        # /auth/me 失败 → 工具错误透传（stdio 独立取用户）
        self.stack.center.on("/api/v1/auth/me", lambda req: H.problem_reply(401, "auth.token_invalid", request_id="center-me-rid-2", detail="The access token is invalid."))
        err = self.call_err(proc, "feedstock_request_access", {"resource_type": "file", "resource_id": H.FILE_ID, "action": "fetch_raw", "purpose": "x"}, "auth.token_invalid")
        self.assertEqual(err["request_id"], "center-me-rid-2")

    def test_request_access_http_mode_reuses_transport_identity(self):
        srv = self.start_http()
        self.stack.center.clear_requests()
        resp = srv.post_mcp(
            {
                "jsonrpc": "2.0",
                "id": 9,
                "method": "tools/call",
                "params": {
                    "name": "feedstock_request_access",
                    "arguments": {"resource_type": "file", "resource_id": H.FILE_ID, "action": "fetch_raw", "purpose": "HTTP 模式申请", "expires_in_days": 14},
                },
            }
        )
        data = resp.data
        self.assertNotIn("error", data)
        structured = H.validate_tool_success(data["result"], "feedstock_request_access", self.contract)
        reqs = self.stack.center.requests
        self.assertEqual([r.path for r in reqs], ["/api/v1/auth/me", "/api/v1/grants/create"], "HTTP 模式应复用传输层身份，不重复调用 /auth/me")
        body = reqs[1].json()
        self.assertEqual(body["subject"], {"type": "user", "id": H.USER_ID}, "受益人必须为传输层鉴权得到的当前用户")
        self.assertEqual(body["expires_in_days"], 14)
        rid = resp.header("x-request-id")
        self.assertEqual(structured["request_id"], rid)
        for r in reqs:
            self.assertEqual(r.header("x-request-id"), rid)


if __name__ == "__main__":
    unittest.main()
