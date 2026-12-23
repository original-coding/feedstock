"""MCP 契约一致性测试（黑盒：真实构建的二进制 + spec/mcp 机器可读契约）。

覆盖：
- spec/mcp/*.json 可解析、相互引用完整；
- examples 的请求/结果/错误示例符合 tools.json / tool-error schema；
- 真实二进制 `initialize` 与 `tools/list` 与 server.json / tools.json 深度一致
  （工具名、顺序、标题、描述、输入/输出 schema、annotations）。
"""
from __future__ import annotations

import json
import shutil
import tempfile
import unittest
from pathlib import Path

import harness as H


class ContractSpecTest(unittest.TestCase):
    """纯契约文件校验（不需要二进制）。"""

    @classmethod
    def setUpClass(cls):
        cls.contract = H.load_contract()
        cls.tools = cls.contract["tools"]["tools"]
        cls.tool_names = [t["name"] for t in cls.tools]

    def test_spec_files_parse_and_cross_reference(self):
        server = self.contract["server"]
        errors = self.contract["errors"]
        self.assertEqual(server["tool_order"], self.tool_names, "server.json tool_order 应与 tools.json 顺序一致")
        self.assertEqual(errors["schema_version"], "1")
        self.assertTrue((H.SPEC_MCP / errors["tool_error"]["text_json_schema"]).is_file())
        self.assertTrue((H.SPEC_MCP / "server.json").is_file())
        for code in errors["local_tool_codes"]:
            self.assertRegex(code, r"^mcp\.[a-z][a-z0-9_]*$", "本地错误码必须是 mcp.*")
        for code, status in errors["transport_problem"]["mcp_codes"].items():
            self.assertRegex(code, r"^mcp\.[a-z][a-z0-9_]*$")
            self.assertIn(status, (403, 404, 405, 406, 413, 415))
        self.assertIn("auth.login_required", errors["transport_problem"]["reused_codes"])
        self.assertIn("auth.token_invalid", errors["transport_problem"]["reused_codes"])

    def test_mcp_identifiers_use_underscores(self):
        self.assertEqual(self.contract["server"]["initialize_result"]["serverInfo"]["name"], "feedstock_mcp")
        for name in self.tool_names:
            self.assertRegex(name, r"^feedstock_[a-z0-9_]+$", "MCP 工具名必须使用下划线连接")
            self.assertNotIn("-", name, "MCP 工具名不得包含中划线")

    def test_tools_contract_shape(self):
        self.assertEqual(len(self.tools), 4)
        self.assertEqual(
            self.tool_names,
            [
                "feedstock_search_projects",
                "feedstock_get_project",
                "feedstock_request_access",
                "feedstock_download_file",
            ],
        )
        for tool in self.tools:
            for key in ("name", "title", "description", "inputSchema", "outputSchema", "annotations"):
                self.assertIn(key, tool, f"{tool.get('name')} 缺少 {key}")
            self.assertTrue(tool["description"].strip(), f"{tool['name']} description 不能为空")
            self.assertEqual(tool["inputSchema"].get("additionalProperties"), False, f"{tool['name']} inputSchema 必须拒绝未知字段")
            self.assertEqual(tool["outputSchema"].get("additionalProperties"), False, f"{tool['name']} outputSchema 必须拒绝未知字段")

    def test_examples_validate_against_schemas(self):
        examples = self.contract["examples"]
        by_name = H.tools_by_name(self.contract)
        for stem in ("search_projects", "get_project", "request_access", "download_file"):
            req = examples[f"{stem}.request.json"]
            res = examples[f"{stem}.result.json"]
            tool_name = req["params"]["name"]
            self.assertIn(tool_name, by_name)
            # 请求参数符合 inputSchema
            H.validate_schema(by_name[tool_name]["inputSchema"], req["params"]["arguments"], f"{stem}.request.arguments")
            # 结果封装与输出 schema
            result = res["result"]
            self.assertIs(result["isError"], False)
            structured = result["structuredContent"]
            H.validate_schema(by_name[tool_name]["outputSchema"], structured, f"{stem}.result.structuredContent")
            text = result["content"][0]["text"]
            self.assertNotIn("\n", text, "content[0].text 必须是紧凑 JSON")
            self.assertEqual(json.loads(text), structured, "content[0].text 解析值必须等于 structuredContent")
            self.assertEqual(structured["schema_version"], "1")
        # 错误示例
        for stem in ("invalid_arguments", "resource_not_found"):
            req = examples[f"{stem}.request.json"]
            res = examples[f"{stem}.result.json"]["result"]
            self.assertIs(res["isError"], True)
            self.assertNotIn("structuredContent", res)
            err = json.loads(res["content"][0]["text"])
            H.validate_schema(self.contract["tool_error_schema"], err, f"{stem}.result.error")
            self.assertIn(req["params"]["name"], by_name)

    def test_initialize_example_matches_server_contract(self):
        examples = self.contract["examples"]
        server = self.contract["server"]
        req = examples["initialize.request.json"]
        res = examples["initialize.result.json"]
        self.assertEqual(res["result"], server["initialize_result"])
        self.assertEqual(req["params"]["protocolVersion"], server["default_protocol_version"])
        self.assertEqual(res["result"]["protocolVersion"], req["params"]["protocolVersion"])
        # 示例应为合成数据，不含真实 PAT 前缀
        blob = json.dumps(examples, ensure_ascii=False)
        for pat in ("fspat_", "fst_", "fsc_"):
            self.assertNotIn(pat, blob, f"示例不应包含真实凭据前缀 {pat}")


class LiveContractTest(unittest.TestCase):
    """真实二进制与契约的逐值一致性。"""

    def setUp(self):
        H.require_binary()
        self.tmp = Path(tempfile.mkdtemp(prefix="mcp-contract-"))
        self.stack = H.FakeStack(self.tmp)
        self.addCleanup(shutil.rmtree, self.tmp, ignore_errors=True)
        self.addCleanup(self.stack.close)
        self.proc = H.MCPStdio(H.DEFAULT_BINARY, self.stack.stdio_args()).start()
        self.addCleanup(self.proc.kill)

    def tearDown(self):
        self.proc.close()

    def test_initialize_live_matches_example_and_server_json(self):
        contract = H.load_contract()
        example_req = contract["examples"]["initialize.request.json"]
        expected = contract["examples"]["initialize.result.json"]
        self.proc.send_obj(example_req)
        got = self.proc.read_json()
        self.assertEqual(got, expected, "live initialize 应逐值等于 initialize.result.json")
        self.assertEqual(got["result"], contract["server"]["initialize_result"])
        # 通知不产生输出
        self.proc.notify("notifications/initialized")
        self.proc.assert_no_stdout()

    def test_tools_list_live_matches_tools_json_exactly(self):
        contract = H.load_contract()
        init = self.proc.initialize()
        self.assertIn("result", init)
        resp = self.proc.request("tools/list", req_id=2)
        self.assertNotIn("error", resp, f"tools/list 不应报错: {resp!r}")
        result = resp["result"]
        self.assertEqual(set(result.keys()), {"tools"}, "tools/list result 不得包含 nextCursor 或额外字段")
        self.assertEqual(result["tools"], contract["tools"]["tools"], "tools/list 必须与 spec/mcp/tools.json 逐值一致（含顺序/描述/schema/annotations）")
        names = [t["name"] for t in result["tools"]]
        self.assertEqual(names, contract["server"]["tool_order"])

    def test_tools_list_accepts_meta_and_rejects_cursor(self):
        self.proc.initialize()
        ok = self.proc.request("tools/list", {"_meta": {"progressToken": "p1"}}, req_id=2)
        self.assertIn("result", ok)
        bad = self.proc.request("tools/list", {"cursor": "next"}, req_id=3)
        self.assertEqual(bad["error"]["code"], -32602)
        for req_id, params in ((4, []), (5, "x"), (6, {"other": 1}), (7, {"_meta": "not-object"})):
            resp = self.proc.request("tools/list", params, req_id=req_id)
            self.assertEqual(resp["error"]["code"], -32602, f"params={params!r} 应返回 -32602")

    def test_example_error_payloads_match_live_binary(self):
        contract = H.load_contract()
        examples = contract["examples"]
        # invalid_arguments 示例：真实二进制应产生同 code/message（request_id 为本次调用生成）
        self.proc.initialize()
        self.proc.send_obj(examples["invalid_arguments.request.json"])
        got = self.proc.read_json()
        expected_err = json.loads(examples["invalid_arguments.result.json"]["result"]["content"][0]["text"])
        err = H.assert_tool_error(self, got["result"], contract, code=expected_err["code"])
        self.assertEqual(err["message"], expected_err["message"], "参数错误 message 应与示例一致")
        self.assertRegex(err["request_id"], r"^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$")

        # resource_not_found 示例：fake 中心返回 404 problem（带安全说明），MCP 透传 code 与 message
        detail = "The resource does not exist or is not visible to the caller."

        def not_found(req):
            return H.problem_reply(404, "resource.not_found", request_id=req.header("x-request-id"), detail=detail)

        self.stack.center.on("/api/v1/projects/detail", not_found)
        self.proc.send_obj(examples["resource_not_found.request.json"])
        got2 = self.proc.read_json()
        expected_err2 = json.loads(examples["resource_not_found.result.json"]["result"]["content"][0]["text"])
        err2 = H.assert_tool_error(self, got2["result"], contract, code="resource.not_found")
        self.assertEqual(err2["message"], expected_err2["message"])


if __name__ == "__main__":
    unittest.main()
