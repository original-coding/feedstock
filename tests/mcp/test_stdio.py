"""stdio JSON-RPC 协议测试（真实构建的二进制 + fake 中心）。

覆盖：initialize/通知/tools/list/ping、非法 JSON/信封、未知方法/工具、参数校验、
超限行、stdout 仅协议消息、EOF/SIGINT 退出码、CLI 配置与秘密不泄露。
"""
from __future__ import annotations

import json
import os
import shutil
import signal
import stat
import tempfile
import unittest
from pathlib import Path

import harness as H


class StdioTestBase(unittest.TestCase):
    def setUp(self):
        H.require_binary()
        self.tmp = Path(tempfile.mkdtemp(prefix="mcp-stdio-"))
        self.stack = H.FakeStack(self.tmp)
        self.procs: list[H.MCPStdio] = []
        self.addCleanup(shutil.rmtree, self.tmp, ignore_errors=True)
        self.addCleanup(self.stack.close)

    def new_proc(self, extra_args: list[str] | None = None, env: dict[str, str] | None = None) -> H.MCPStdio:
        proc = H.MCPStdio(H.DEFAULT_BINARY, self.stack.stdio_args(extra_args or []), env=env).start()
        self.procs.append(proc)
        return proc

    def tearDown(self):
        for p in self.procs:
            try:
                p.close()
            except Exception:  # noqa: BLE001
                p.kill()

    def assert_stdout_protocol_only(self, proc: H.MCPStdio, label: str = "stdio"):
        raw = proc.stdout_bytes
        text = raw.decode("utf-8", "replace")
        lines = [ln for ln in text.split("\n") if ln.strip()]
        self.assertTrue(lines, f"{label}: 应有协议输出")
        for i, line in enumerate(lines):
            try:
                obj = json.loads(line)
            except Exception as exc:  # noqa: BLE001
                self.fail(f"{label}: stdout 第 {i + 1} 行不是合法 JSON（stdout 只能写协议消息）: {line[:100]!r}（{exc}）")
            self.assertIsInstance(obj, dict, f"{label}: stdout 行必须是 JSON-RPC 对象")
            self.assertEqual(obj.get("jsonrpc"), "2.0", f"{label}: stdout 行缺少 jsonrpc=2.0")
            self.assertTrue("result" in obj or "error" in obj, f"{label}: stdout 行既无 result 也无 error")


class StdioLifecycleTest(StdioTestBase):
    def test_initialize_tools_list_ping_and_notifications(self):
        proc = self.new_proc()
        init = proc.initialize(req_id=1)
        self.assertEqual(init["id"], 1)
        self.assertEqual(init["result"]["protocolVersion"], "2025-11-25")
        self.assertEqual(init["result"]["serverInfo"]["name"], "feedstock_mcp")
        # 通知：initialized / cancelled / 未知通知都不产生 stdout 输出
        proc.notify("notifications/initialized")
        proc.notify("notifications/cancelled", {"requestId": 1, "reason": "test"})
        proc.notify("notifications/unknown_custom", {"anything": True})
        proc.assert_no_stdout(0.4)
        # ping 接受并返回 {}
        ping = proc.request("ping", req_id=2)
        self.assertEqual(ping["result"], {})
        # ping 忽略 params
        ping2 = proc.request("ping", {"ignored": [1, 2]}, req_id=3)
        self.assertEqual(ping2["result"], {})
        # tools/list 无需 notifications/initialized 也接受
        listing = proc.request("tools/list", req_id=4)
        self.assertEqual([t["name"] for t in listing["result"]["tools"]], H.load_contract()["server"]["tool_order"])
        # 字符串 id 原样回显
        ping3 = proc.request("ping", req_id="id-string")
        self.assertEqual(ping3["id"], "id-string")
        # EOF 退出 0
        code = proc.close()
        self.assertEqual(code, 0, "stdin EOF 后应以 0 退出")
        self.assert_stdout_protocol_only(proc)
        H.assert_text_clean(self, proc.stdout_bytes.decode("utf-8", "replace"), "stdio stdout")
        H.assert_text_clean(self, proc.stderr_text, "stdio stderr")

    def test_ping_before_initialize_and_initialize_not_required_for_ping(self):
        proc = self.new_proc()
        p = proc.request("ping", req_id=1)
        self.assertEqual(p["result"], {})
        # initialize 前其他请求一律 -32600
        for req_id, method in ((2, "tools/list"), (3, "tools/call"), (4, "unknown/method")):
            resp = proc.request(method, {} if method != "tools/list" else None, req_id=req_id)
            self.assertEqual(resp["error"]["code"], -32600, f"{method} 未初始化应 -32600")
        # 仍可 initialize
        init = proc.initialize(req_id=5)
        self.assertIn("result", init)

    def test_duplicate_initialize_rejected(self):
        proc = self.new_proc()
        self.assertIn("result", proc.initialize(req_id=1))
        dup = proc.initialize(req_id=2)
        self.assertEqual(dup["error"]["code"], -32600)
        self.assertEqual(dup["id"], 2)

    def test_initialize_param_validation(self):
        proc = self.new_proc()
        cases = [
            None,
            {},
            {"protocolVersion": "2025-11-25"},
            {"protocolVersion": 1, "capabilities": {}, "clientInfo": {"name": "a", "version": "1"}},
            {"protocolVersion": "2025-11-25", "capabilities": [], "clientInfo": {"name": "a", "version": "1"}},
            {"protocolVersion": "2025-11-25", "capabilities": {}, "clientInfo": {"name": "a"}},
            {"protocolVersion": "2025-11-25", "capabilities": {}, "clientInfo": {"version": "1"}},
            {"protocolVersion": "2025-11-25", "capabilities": {}, "clientInfo": {"name": 1, "version": "1"}},
            {"protocolVersion": "2025-11-25", "capabilities": {}, "clientInfo": {"name": "a", "version": "1", "title": 3}},
        ]
        for i, params in enumerate(cases, start=1):
            resp = proc.request("initialize", params, req_id=i)
            self.assertEqual(resp["error"]["code"], -32602, f"initialize params={params!r} 应 -32602")
        # 失败后仍可正常 initialize；未知字段忽略、客户端 capabilities 只做结构校验
        ok = proc.request(
            "initialize",
            {"protocolVersion": "2025-11-25", "capabilities": {"roots": {}, "experimental": {}}, "clientInfo": {"name": "a", "version": "1"}, "extra": 1},
            req_id=100,
        )
        self.assertIn("result", ok, "initialize 应忽略未知字段并接受客户端 capabilities")
        # 重复 initialize → -32600
        dup = proc.request(
            "initialize",
            {"protocolVersion": "2025-11-25", "capabilities": {}, "clientInfo": {"name": "a", "version": "1"}},
            req_id=101,
        )
        self.assertEqual(dup["error"]["code"], -32600)

    def test_protocol_version_negotiation(self):
        proc = self.new_proc()
        r1 = proc.initialize(version="2025-06-18", req_id=1)
        self.assertEqual(r1["result"]["protocolVersion"], "2025-06-18", "支持的版本应原样回显")
        proc2 = self.new_proc()
        r2 = proc2.initialize(version="2026-07-28", req_id=1)
        self.assertEqual(r2["result"]["protocolVersion"], "2025-11-25", "不支持的版本应回落到服务端最新支持版本")
        proc3 = self.new_proc()
        r3 = proc3.initialize(version="1999-01-01", req_id=1)
        self.assertEqual(r3["result"]["protocolVersion"], "2025-11-25")

    def test_sigint_exits_zero(self):
        proc = self.new_proc()
        self.assertIn("result", proc.initialize(req_id=1))
        assert proc.proc is not None
        proc.proc.send_signal(signal.SIGINT)
        code = proc.wait_exit(timeout=10)
        self.assertEqual(code, 0, "SIGINT 应优雅关闭并以 0 退出")


class StdioErrorsTest(StdioTestBase):
    def test_parse_and_invalid_request_errors(self):
        proc = self.new_proc()
        self.assertIn("result", proc.initialize(req_id=1))

        # 非法 JSON → -32700 id null
        proc.send_raw(b"{not-json\n")
        resp = proc.read_json()
        self.assertEqual(resp["error"]["code"], -32700)
        self.assertIsNone(resp["id"])

        # 非法 UTF-8 → -32700 id null
        proc.send_raw(b"\xff\xfe\xfd\n")
        resp = proc.read_json()
        self.assertEqual(resp["error"]["code"], -32700)
        self.assertIsNone(resp["id"])

        # 批处理数组 → -32600 id null
        proc.send_obj([{"jsonrpc": "2.0", "id": 1, "method": "ping"}])
        resp = proc.read_json()
        self.assertEqual(resp["error"]["code"], -32600)
        self.assertIsNone(resp["id"])

        # 非对象 JSON → -32600 id null
        proc.send_raw(b'"hello"\n')
        resp = proc.read_json()
        self.assertEqual(resp["error"]["code"], -32600)
        self.assertIsNone(resp["id"])

        # 非法 id（bool/null/小数/对象/数组）→ -32600 id null
        for bad in (
            '{"jsonrpc":"2.0","id":true,"method":"ping"}',
            '{"jsonrpc":"2.0","id":null,"method":"ping"}',
            '{"jsonrpc":"2.0","id":1.5,"method":"ping"}',
            '{"jsonrpc":"2.0","id":{},"method":"ping"}',
            '{"jsonrpc":"2.0","id":[],"method":"ping"}',
        ):
            proc.send_raw(bad.encode() + b"\n")
            resp = proc.read_json()
            self.assertEqual(resp["error"]["code"], -32600, f"{bad} 应 -32600")
            self.assertIsNone(resp["id"], f"{bad} 的响应 id 应为 null")

        # jsonrpc 非 2.0 / 缺失 / method 非法（合法 id 时回显）
        for raw, expect_id in (
            ('{"id":10,"method":"ping"}', 10),
            ('{"jsonrpc":"1.0","id":11,"method":"ping"}', 11),
            ('{"jsonrpc":"2.0","id":12,"method":""}', 12),
            ('{"jsonrpc":"2.0","id":13}', 13),
        ):
            proc.send_raw(raw.encode() + b"\n")
            resp = proc.read_json()
            self.assertEqual(resp["error"]["code"], -32600, f"{raw} 应 -32600")
            self.assertEqual(resp["id"], expect_id, f"{raw} 应回显合法 id")

        # 空行/纯空白行忽略；之后仍能正常 ping
        proc.send_raw(b"\n   \n\t\n")
        pong = proc.request("ping", req_id=20)
        self.assertEqual(pong["result"], {})
        self.assertEqual(pong["id"], 20)

    def test_unknown_method_and_unknown_tool(self):
        proc = self.new_proc()
        self.assertIn("result", proc.initialize(req_id=1))
        resp = proc.request("does/not/exist", req_id=2)
        self.assertEqual(resp["error"]["code"], -32601)

        resp = proc.request("tools/call", {"name": "feedstock_unknown_tool", "arguments": {}}, req_id=3)
        self.assertEqual(resp["error"]["code"], -32602)
        self.assertIn("Unknown tool", resp["error"]["message"])

        # tools/call params 结构错误 → -32602
        for i, params in enumerate(
            (
                None,
                [],
                {},
                {"arguments": {}},
                {"name": 1, "arguments": {}},
                {"name": "feedstock_search_projects", "arguments": []},
                {"name": "feedstock_search_projects", "arguments": None},
                {"name": "feedstock_search_projects", "arguments": {}, "extra": 1},
                {"name": "feedstock_search_projects", "arguments": {}, "_meta": "x"},
            ),
            start=10,
        ):
            resp = proc.request("tools/call", params, req_id=i)
            self.assertEqual(resp["error"]["code"], -32602, f"tools/call params={params!r} 应 -32602")
        # _meta 对象允许
        ok = proc.request("tools/call", {"name": "feedstock_search_projects", "arguments": {}, "_meta": {"progressToken": "x"}}, req_id=30)
        self.assertIn("result", ok)

    def test_schema_invalid_arguments_are_tool_errors_without_center_calls(self):
        contract = H.load_contract()
        proc = self.new_proc()
        proc.initialize(req_id=1)
        bad_cases = [
            ("feedstock_search_projects", {"rrf_k": 7}),
            ("feedstock_search_projects", {"candidate_k": 10}),
            ("feedstock_search_projects", {"semantic_min_score": 0.1}),
            ("feedstock_search_projects", {"metadata_min_score": 0.1}),
            ("feedstock_search_projects", {"lexical_weight": 0.5}),
            ("feedstock_search_projects", {"metadata_weight": 0.5}),
            ("feedstock_search_projects", {"semantic_weight": 0.5}),
            ("feedstock_search_projects", {"page_size": 20}),
            ("feedstock_search_projects", {"top_k": 0}),
            ("feedstock_search_projects", {"top_k": 201}),
            ("feedstock_search_projects", {"page": 0}),
            ("feedstock_search_projects", {"q": "x" * 2049}),
            ("feedstock_search_projects", {"tags": ["a"] * 129}),
            ("feedstock_search_projects", {"tags": ["x" * 65]}),
            ("feedstock_search_projects", {"connector_id": "not-a-uuid"}),
            ("feedstock_search_projects", {"updated_from": "not-a-date"}),
            ("feedstock_search_projects", {"updated_from": "2026-01-02T00:00:00Z", "updated_to": "2026-01-01T00:00:00Z"}),
            ("feedstock_search_projects", {"role": "admin"}),
            ("feedstock_search_projects", {"permissions": ["manage_grants"]}),
            ("feedstock_search_projects", {"user_id": H.OTHER_USER_ID}),
            ("feedstock_get_project", {}),
            ("feedstock_get_project", {"project_id": "not-a-uuid"}),
            ("feedstock_get_project", {"project_id": "00000000-0000-0000-0000-000000000000"}),
            ("feedstock_get_project", {"project_id": H.PROJECT_ID, "role": "admin"}),
            ("feedstock_request_access", {"resource_type": "file", "resource_id": H.FILE_ID, "action": "manage_grants", "purpose": "x"}),
            ("feedstock_request_access", {"resource_type": "file", "resource_id": H.FILE_ID, "action": "fetch_raw", "purpose": "   "}),
            ("feedstock_request_access", {"resource_type": "file", "resource_id": H.FILE_ID, "action": "fetch_raw", "purpose": "x", "subject": {"type": "user", "id": H.OTHER_USER_ID}}),
            ("feedstock_request_access", {"resource_type": "file", "resource_id": H.FILE_ID, "action": "fetch_raw", "purpose": "x", "expires_in_days": 0}),
            ("feedstock_request_access", {"resource_type": "file", "resource_id": H.FILE_ID, "action": "fetch_raw", "purpose": "x", "expires_in_days": 3651}),
            ("feedstock_download_file", {"file_id": H.FILE_ID}),
            ("feedstock_download_file", {"project_id": H.PROJECT_ID}),
            ("feedstock_download_file", {"file_id": "bad", "project_id": H.PROJECT_ID}),
            ("feedstock_download_file", {"file_id": H.FILE_ID, "project_id": H.PROJECT_ID, "filename": "x.txt"}),
        ]
        for i, (tool, args) in enumerate(bad_cases, start=2):
            resp = proc.call_tool(tool, args, req_id=100 + i)
            err = H.assert_tool_error(self, resp["result"], contract, code="mcp.invalid_arguments")
            self.assertRegex(err["request_id"], r"^[A-Za-z0-9_.-]{1,128}$")
        # 参数校验失败不发起任何中心请求
        self.assertEqual(self.stack.center.requests, [], "参数校验失败不应访问中心")

    def test_oversized_line_returns_parse_error_and_continues(self):
        proc = self.new_proc()
        proc.initialize(req_id=1)
        big = b'{"jsonrpc":"2.0","id":9,"method":"ping","params":{"pad":"' + b"x" * (1024 * 1024) + b'"}}\n'
        proc.send_raw(big)
        resp = proc.read_json()
        self.assertEqual(resp["error"]["code"], -32700, "超过 1 MiB 的行应返回 -32700")
        self.assertIsNone(resp["id"])
        # 超限行后继续处理后续正常行
        pong = proc.request("ping", req_id=42)
        self.assertEqual(pong["result"], {})
        self.assertEqual(pong["id"], 42)

    def test_stdout_only_protocol_and_logs_do_not_leak(self):
        proc = self.new_proc()
        init = proc.initialize(req_id=1)
        self.assertIn("result", init)
        proc.notify("notifications/initialized")
        proc.request("ping", req_id=2)
        proc.request("tools/list", req_id=3)
        proc.request("unknown/method", req_id=4)
        proc.send_raw(b"{broken\n")
        proc.read_json()
        # 工具参数错误（不访问中心）
        resp = proc.call_tool("feedstock_search_projects", {"rrf_k": 1}, req_id=5)
        H.assert_tool_error(self, resp["result"], H.load_contract(), code="mcp.invalid_arguments")
        proc.close()
        self.assert_stdout_protocol_only(proc)
        stdout_text = proc.stdout_bytes.decode("utf-8", "replace")
        stderr_text = proc.stderr_text
        # 日志不得包含 PAT、ticket 或原始数据标记
        H.assert_text_clean(self, stdout_text, "stdio stdout")
        H.assert_text_clean(self, stderr_text, "stdio stderr")
        self.assertNotIn("Authorization", stderr_text, "日志不得记录 Authorization 头")
        # stdout 中不得出现日志/横幅文本
        for token in ("level=", "http_request", "tool_call", "feedstock-mcp 0.1.0 -"):
            self.assertNotIn(token, stdout_text, f"stdout 不应包含日志/横幅文本 {token!r}")


class CliTest(unittest.TestCase):
    """--help/--version 与启动配置退出码（不需要 fake 中心）。"""

    def setUp(self):
        H.require_binary()
        self.tmp = Path(tempfile.mkdtemp(prefix="mcp-cli-"))
        self.addCleanup(shutil.rmtree, self.tmp, ignore_errors=True)
        self.download_dir = self.tmp / "downloads"
        self.download_dir.mkdir(mode=0o700)
        os.chmod(self.download_dir, 0o700)

    def test_version_matches_contract_and_requires_no_config(self):
        contract = H.load_contract()
        expected_version = contract["server"]["initialize_result"]["serverInfo"]["version"]
        res = H.run_process(H.DEFAULT_BINARY, ["--version"])
        self.assertEqual(res.code, 0)
        self.assertEqual(res.stdout, f"feedstock-mcp {expected_version}\n")
        self.assertEqual(res.stderr, "")
        # --version 可在任意位置并短路
        res2 = H.run_process(H.DEFAULT_BINARY, ["--center-url", "https://x", "--version"])
        self.assertEqual(res2.code, 0)
        self.assertTrue(res2.stdout.startswith("feedstock-mcp "))

    def test_help_lists_config_and_never_echoes_values(self):
        secret_pat = "fspat_HelpLeakCheck0123456789abcdef"
        secret_center = "https://secret-center.invalid"
        env = {
            "FEEDSTOCK_MCP_PAT": secret_pat,
            "FEEDSTOCK_CENTER_URL": secret_center,
            "FEEDSTOCK_MCP_DOWNLOAD_DIR": str(self.download_dir),
        }
        res = H.run_process(H.DEFAULT_BINARY, ["--help"], env=env)
        self.assertEqual(res.code, 0, f"--help 应退出 0: {res.stderr[:200]}")
        for flag in (
            "--transport", "--center-url", "--pat-file", "--ca-file", "--download-dir",
            "--listen", "--tls-cert", "--tls-key", "--allowed-origin", "--max-download-bytes",
            "--help", "--version",
        ):
            self.assertIn(flag, res.stdout, f"--help 应列出 {flag}")
        for env_name in ("FEEDSTOCK_MCP_PAT", "FEEDSTOCK_MCP_PAT_FILE", "FEEDSTOCK_CENTER_URL", "FEEDSTOCK_MCP_DOWNLOAD_DIR"):
            self.assertIn(env_name, res.stdout, f"--help 应列出环境变量 {env_name}")
        self.assertNotIn(secret_pat, res.stdout + res.stderr, "--help 不得回显 PAT 值")
        self.assertNotIn(secret_center, res.stdout + res.stderr, "--help 不得回显中心地址")
        self.assertEqual(res.stderr, "")

    def test_startup_config_errors_exit_2(self):
        pat_file = self.tmp / "pat"
        pat_file.write_text(H.TEST_PAT + "\n", encoding="utf-8")
        pat_file.chmod(0o600)
        base = ["--center-url", "https://127.0.0.1:1", "--download-dir", str(self.download_dir), "--pat-file", str(pat_file)]
        cases = {
            "缺少 center-url": ["--download-dir", str(self.download_dir), "--pat-file", str(pat_file)],
            "缺少 download-dir": ["--center-url", "https://127.0.0.1:1", "--pat-file", str(pat_file)],
            "缺少 PAT": ["--center-url", "https://127.0.0.1:1", "--download-dir", str(self.download_dir)],
            "未知参数": [*base, "--bogus"],
            "位置参数": [*base, "positional"],
            "stdio 传 --listen": [*base, "--listen", "127.0.0.1:8765"],
            "非法 transport": [*base, "--transport", "sse"],
            "非法 center-url（http）": ["--center-url", "http://127.0.0.1:1", "--download-dir", str(self.download_dir), "--pat-file", str(pat_file)],
            "非法 max-download-bytes": [*base, "--max-download-bytes", "0"],
        }
        for label, argv in cases.items():
            res = H.run_process(H.DEFAULT_BINARY, argv)
            self.assertEqual(res.code, 2, f"{label}: 期望退出码 2，实际 {res.code}（stderr={res.stderr[:160]!r}）")
            self.assertEqual(res.stdout, "", f"{label}: 配置错误不应写 stdout")
            self.assertTrue(res.stderr.strip(), f"{label}: 配置错误应写 stderr 说明")
            H.assert_text_clean(self, res.stderr, f"{label} stderr")

    def test_download_dir_and_pat_validation(self):
        pat_file = self.tmp / "pat"
        pat_file.write_text(H.TEST_PAT + "\n", encoding="utf-8")
        pat_file.chmod(0o600)

        def argv_for(download_dir: str, pat: str | None = str(pat_file), extra: list[str] | None = None) -> list[str]:
            a = ["--center-url", "https://127.0.0.1:1", "--download-dir", download_dir]
            if pat is not None:
                a += ["--pat-file", pat]
            return a + (extra or [])

        # 下载目录不得为文件系统根目录；既有目录必须恰为 0700
        res = H.run_process(H.DEFAULT_BINARY, argv_for("/"))
        self.assertEqual(res.code, 2, "下载目录 / 应退出 2")
        self.assertEqual(res.stdout, "")
        bad_dir = self.tmp / "bad-mode"
        bad_dir.mkdir()
        os.chmod(bad_dir, 0o755)
        res = H.run_process(H.DEFAULT_BINARY, argv_for(str(bad_dir)))
        self.assertEqual(res.code, 2, "非 0700 的既有下载目录应退出 2")
        os.chmod(bad_dir, 0o700)
        res = H.run_process(H.DEFAULT_BINARY, argv_for(str(bad_dir)))
        self.assertEqual(res.code, 0, "0700 下载目录 + stdin EOF 应正常退出 0")

        # 不存在的下载目录按 0700 递归创建；EOF 后以 0 退出
        nested = self.tmp / "new" / "nested-downloads"
        res = H.run_process(H.DEFAULT_BINARY, argv_for(str(nested)))
        self.assertEqual(res.code, 0, f"缺失下载目录应自动创建并以 0 退出: {res.stderr[:160]}")
        self.assertTrue(nested.is_dir())
        self.assertEqual(stat.S_IMODE(nested.stat().st_mode), 0o700, "自动创建的下载目录必须为 0700")

        # 无效 CA 文件 → 2
        res = H.run_process(H.DEFAULT_BINARY, argv_for(str(bad_dir), extra=["--ca-file", str(pat_file)]))
        self.assertEqual(res.code, 2, "非法 CA 文件应退出 2")

        # PAT 文件：空白/空、控制字符、目录 → 2
        empty_pat = self.tmp / "empty-pat"
        empty_pat.write_text("  \n\t \n", encoding="utf-8")
        empty_pat.chmod(0o600)
        ctrl_pat = self.tmp / "ctrl-pat"
        ctrl_pat.write_bytes(b"pat\x01value\n")
        ctrl_pat.chmod(0o600)
        for label, bad_pat in (("空白 PAT 文件", empty_pat), ("含控制字符 PAT 文件", ctrl_pat), ("PAT 路径为目录", self.tmp)):
            res = H.run_process(H.DEFAULT_BINARY, argv_for(str(bad_dir), str(bad_pat)))
            self.assertEqual(res.code, 2, f"{label}: 应退出 2")
            self.assertEqual(res.stdout, "")
        # PAT 值也可来自环境变量；文件优先时不受无效环境变量影响
        res = H.run_process(
            H.DEFAULT_BINARY,
            ["--center-url", "https://127.0.0.1:1", "--download-dir", str(bad_dir)],
            env={"FEEDSTOCK_MCP_PAT": H.TEST_PAT},
        )
        self.assertEqual(res.code, 0, "仅 FEEDSTOCK_MCP_PAT 时也应可启动并在 EOF 后退出 0")
        res = H.run_process(
            H.DEFAULT_BINARY,
            argv_for(str(bad_dir), str(pat_file)),
            env={"FEEDSTOCK_MCP_PAT": "env-pat-should-be-ignored"},
        )
        self.assertEqual(res.code, 0, "PAT 文件存在时应忽略环境变量")
        self.assertEqual(res.stdout, "")


if __name__ == "__main__":
    unittest.main()
