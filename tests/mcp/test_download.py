"""下载安全与失败路径测试（真实构建的二进制 + fake 中心/连接器）。

覆盖：成功保存并校验 SHA-256、溯源字段、ticket/PAT 分离与不落日志；
hash 不匹配、目录穿越与不安全文件名、空/超限/截断响应、连接器离线/problem/重定向、
目标冲突（目录/符号链接）与原子替换、ticket 响应校验与缺失文件安全错误。
"""
from __future__ import annotations

import json
import os
import shutil
import stat
import tempfile
import unittest
from pathlib import Path
from urllib.parse import quote

import harness as H


class DownloadBase(unittest.TestCase):
    def setUp(self):
        H.require_binary()
        self.tmp = Path(tempfile.mkdtemp(prefix="mcp-download-"))
        self.stack = H.FakeStack(self.tmp)
        self.procs: list[H.MCPStdio] = []
        self.servers: list[H.MCPHTTP] = []
        self.contract = H.load_contract()
        self._req_id = 200
        self.dl_dir = self.stack.download_dir.resolve()
        # 可由测试覆盖的详情/取票参数
        self.file_path = "reports/annual-report.md"
        self.classification = "L1"
        self.discoverability = "public"
        self.access_status = "direct"
        self.connector_online = True
        self.ticket_hash: str | None = None
        self.ticket_connector_url: str | None = None
        self.ticket_override: dict | None = None
        self.detail_files_override: list[dict] | None = None
        self.install_download_routes()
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

    def install_download_routes(self) -> None:
        def detail(req):
            if self.detail_files_override is not None:
                files = self.detail_files_override
            else:
                files = [
                    H.file_obj(
                        file_id=self.stack.connector.file_id,
                        path=self.file_path,
                        content_hash=self.stack.connector.content_hash,
                        classification=self.classification,
                        discoverability=self.discoverability,
                        access_status=self.access_status,
                        extra={"internal_file_note": "must-not-leak-file"},
                    )
                ]
            d = H.project_detail(
                files=files,
                project_max_classification=self.classification,
                connector_online=self.connector_online,
                extra={"internal_project_note": "must-not-leak-project"},
            )
            return H.json_reply(200, d)

        def ticket(req):
            if self.ticket_override is not None:
                return H.json_reply(200, self.ticket_override)
            fid = req.query_first("file_id") or ""
            th = self.ticket_hash if self.ticket_hash is not None else self.stack.connector.content_hash
            url = self.ticket_connector_url if self.ticket_connector_url is not None else self.stack.connector.fetch_url
            return H.json_reply(
                200,
                H.ticket_obj(ticket=self.stack.connector.ticket, file_id=fid, file_hash=th, connector_url=url),
            )

        self.stack.center.on("/api/v1/projects/detail", detail)
        self.stack.center.on("/api/v1/files/fetch-ticket", ticket)

    def start_stdio(self, extra_args: list[str] | None = None) -> H.MCPStdio:
        p = H.MCPStdio(H.DEFAULT_BINARY, self.stack.stdio_args(extra_args or [])).start()
        self.procs.append(p)
        p.initialize(req_id=1)
        return p

    def start_http(self, extra_args: list[str] | None = None) -> H.MCPHTTP:
        srv = H.MCPHTTP(
            H.DEFAULT_BINARY,
            self.stack.http_args(extra_args or []),
            host="127.0.0.1",
            listen_host="127.0.0.1",
            ca_file=self.stack.ca_file,
            log_dir=self.tmp / "logs" / f"http-{len(self.servers)}",
        )
        srv.start()
        self.servers.append(srv)
        return srv

    def next_id(self) -> int:
        self._req_id += 1
        return self._req_id

    def download(self, proc: H.MCPStdio, *, file_id: str | None = None, project_id: str = H.PROJECT_ID) -> tuple[dict, dict]:
        fid = file_id or self.stack.connector.file_id
        resp = proc.call_tool("feedstock_download_file", {"file_id": fid, "project_id": project_id}, req_id=self.next_id())
        self.assertNotIn("error", resp, f"下载不应返回 JSON-RPC error: {resp!r}")
        structured = H.validate_tool_success(resp["result"], "feedstock_download_file", self.contract)
        return structured, resp["result"]

    def download_err(self, proc: H.MCPStdio, code: str, *, file_id: str | None = None, project_id: str = H.PROJECT_ID) -> dict:
        fid = file_id or self.stack.connector.file_id
        resp = proc.call_tool("feedstock_download_file", {"file_id": fid, "project_id": project_id}, req_id=self.next_id())
        self.assertNotIn("error", resp, f"下载失败应为 isError 工具错误而非 JSON-RPC error: {resp!r}")
        return H.assert_tool_error(self, resp["result"], self.contract, code=code)

    def clean_downloads(self) -> None:
        for child in self.dl_dir.iterdir():
            if child.is_dir() and not child.is_symlink():
                shutil.rmtree(child)
            else:
                child.unlink()

    def dir_entries(self) -> list[str]:
        return sorted(p.name for p in self.dl_dir.iterdir())

    def set_connector_reply(self, reply_fn) -> None:
        self.stack.connector.reply_fn = reply_fn

    def connector_reply_with_headers(
        self,
        headers: list[tuple[str, str]],
        body: bytes | None = None,
        *,
        include_type: bool = True,
        include_hash: bool = True,
        status: int = 200,
        close: bool = False,
        chunks: list[bytes] | None = None,
    ) -> None:
        content = self.stack.connector.content if body is None else body
        hdrs = list(headers)
        names = {k.lower() for k, _ in hdrs}
        if include_type and "content-type" not in names:
            hdrs.insert(0, ("Content-Type", "application/octet-stream"))
        if include_hash and "x-feedstock-content-hash" not in names:
            hdrs.append(("X-Feedstock-Content-Hash", self.stack.connector.content_hash))

        def reply(req):
            return H.Reply(status, hdrs, content, chunks=chunks, close=close)

        self.set_connector_reply(reply)

    def assert_no_files(self, msg: str = "失败后下载目录不应残留文件") -> None:
        self.assertEqual(self.dir_entries(), [], msg)
        self.assertEqual(list(self.dl_dir.glob(".feedstock-tmp-*")), [], msg)


class DownloadSuccessTest(DownloadBase):
    def test_success_saves_file_verifies_hash_and_returns_provenance(self):
        marker = "RAW-MARKER-DOWNLOAD-SUCCESS-7c1d"
        content = (
            "# 年度报告\n\n"
            f"{marker}\n\n"
            "合成测试文件内容：用于验证下载落盘、权限、SHA-256 与溯源字段。\n"
        ).encode("utf-8")
        H.register_secret("raw_markers", marker)
        self.stack.connector.set_file(content, filename="annual-report.md")
        self.stack.center.clear_requests()
        proc = self.start_stdio()

        structured, result = self.download(proc)

        expected_hash = H.sha256_hex(content)
        reqs = self.stack.center.requests
        self.assertEqual([r.path for r in reqs], ["/api/v1/projects/detail", "/api/v1/files/fetch-ticket"], "下载顺序应为详情 → 取票")
        rid = structured["request_id"]
        for r in reqs:
            self.assertEqual(r.header("authorization"), "Bearer " + H.TEST_PAT)
            self.assertEqual(r.header("x-request-id"), rid, "详情/取票请求应携带同一 request_id")
        self.assertEqual(reqs[0].query_map().get("project_id"), H.PROJECT_ID)
        self.assertEqual(reqs[1].query_map().get("file_id"), H.FILE_ID)

        # 连接器只收到 ticket，绝不收到 PAT / Cookie；file_id 作为查询参数；不跟随重定向
        conn_reqs = self.stack.connector.requests
        self.assertEqual(len(conn_reqs), 1)
        creq = conn_reqs[0]
        self.assertEqual(creq.method, "POST")
        self.assertEqual(creq.path, "/v1/files/content")
        self.assertEqual(creq.query_map(), {"file_id": H.FILE_ID})
        self.assertEqual(creq.header("authorization"), "Bearer " + H.TEST_TICKET)
        self.assertNotIn(H.TEST_PAT, json.dumps(creq.headers))
        self.assertIsNone(creq.header("cookie"))
        self.assertEqual(creq.header("accept"), "application/octet-stream")
        self.assertEqual(creq.header("accept-encoding"), "identity")
        self.assertEqual(creq.header("x-request-id"), rid)
        self.assertNotIn(H.TEST_TICKET, creq.raw_query, "ticket 不得出现在 URL")
        self.assertEqual(creq.body, b"")

        # 结果字段与溯源
        self.assertEqual(structured["file_id"], H.FILE_ID)
        self.assertEqual(structured["project_id"], H.PROJECT_ID)
        self.assertEqual(structured["project_name"], "2026 年度经营分析")
        self.assertEqual(structured["connector_id"], H.CONNECTOR_ID)
        self.assertEqual(structured["owner"], H.owner_obj())
        self.assertEqual(structured["path"], "reports/annual-report.md")
        self.assertEqual(structured["content_hash"], expected_hash)
        self.assertEqual(structured["content_hash"], self.stack.connector.content_hash)
        self.assertEqual(structured["bytes"], len(content))
        self.assertEqual(structured["filename"], "annual-report.md")
        self.assertEqual(structured["classification"], "L1")
        self.assertEqual(structured["discoverability"], "public")
        self.assertEqual(structured["access_status"], "direct")
        self.assertEqual(structured["updated_at"], H.UPDATED_AT)
        self.assertIs(structured["connector_online"], True)
        self.assertEqual(structured["request_id"], rid)
        self.assertEqual(structured["schema_version"], "1")
        # 未声明的中心字段不得透传
        blob = json.dumps(structured, ensure_ascii=False)
        self.assertNotIn("must-not-leak-file", blob)
        self.assertNotIn("must-not-leak-project", blob)

        # 落盘：路径在下载目录内、内容与 SHA-256 校验、0600、无临时文件残留
        saved = Path(structured["saved_path"])
        self.assertTrue(saved.is_absolute(), "saved_path 应为绝对路径")
        self.assertEqual(saved.parent, self.dl_dir, "saved_path 必须是下载目录的直接子项")
        self.assertEqual(saved, self.dl_dir / "annual-report.md")
        self.assertTrue(saved.is_file())
        self.assertEqual(saved.read_bytes(), content)
        self.assertEqual(H.sha256_hex(saved.read_bytes()), structured["content_hash"])
        self.assertEqual(stat.S_IMODE(saved.stat().st_mode), 0o600, "最终文件权限必须为 0600")
        self.assertEqual(self.dir_entries(), ["annual-report.md"], "成功路径不得残留临时文件")
        self.assertEqual(stat.S_IMODE(self.dl_dir.stat().st_mode), 0o700)

        # stdout 只返回元数据，不返回原文；日志/输出不含 PAT、ticket、原文标记
        self.assertNotIn(marker, json.dumps(structured, ensure_ascii=False), "工具结果不得包含原文")
        self.assertNotIn(marker, result["content"][0]["text"], "工具结果文本不得包含原文")
        stdout_text = proc.stdout_bytes.decode("utf-8", "replace")
        stderr_text = proc.stderr_text
        H.assert_text_clean(self, stdout_text, "下载 stdout")
        H.assert_text_clean(self, stderr_text, "下载 stderr")
        self.assertNotIn(marker, stdout_text, "stdout 不得输出原文标记")
        self.assertNotIn(marker, stderr_text, "stderr 日志不得输出原文标记")
        self.assertNotIn(H.TEST_TICKET, stdout_text)
        self.assertNotIn(H.TEST_TICKET, stderr_text)
        self.assertNotIn(str(self.dl_dir), stderr_text, "日志不得记录下载目录路径")
        self.assertNotIn("annual-report.md", stderr_text, "日志不得记录文件名/路径")
        # ticket 不写入结果、文件名或文件内容
        self.assertNotIn(H.TEST_TICKET, json.dumps(structured, ensure_ascii=False))
        self.assertNotIn(H.TEST_TICKET.encode(), saved.read_bytes())

    def test_success_accepts_uppercase_header_hash_and_replaces_existing_file(self):
        content = b"new-version-content\n"
        self.stack.connector.set_file(content, filename="annual-report.md")
        # 已有普通文件：允许原子替换，新权限 0600
        old = self.dl_dir / "annual-report.md"
        old.write_bytes(b"old-content")
        os.chmod(old, 0o644)

        def reply(req):
            return H.Reply(
                200,
                [
                    ("Content-Type", "application/octet-stream"),
                    ("Content-Disposition", 'attachment; filename="annual-report.md"'),
                    ("X-Feedstock-Content-Hash", self.stack.connector.content_hash.upper()),
                ],
                content,
            )

        self.set_connector_reply(reply)
        proc = self.start_stdio()
        structured, _ = self.download(proc)
        self.assertEqual(structured["content_hash"], H.sha256_hex(content))
        self.assertEqual(old.read_bytes(), content)
        self.assertEqual(stat.S_IMODE(old.stat().st_mode), 0o600, "覆盖后新文件权限应为 0600")
        self.assertEqual(self.dir_entries(), ["annual-report.md"])

    def test_download_http_mode_success(self):
        content = b"http-mode-download-content\n"
        self.stack.connector.set_file(content, filename="annual-report.md")
        srv = self.start_http()
        self.stack.center.clear_requests()
        resp = srv.post_mcp(
            {
                "jsonrpc": "2.0",
                "id": 21,
                "method": "tools/call",
                "params": {"name": "feedstock_download_file", "arguments": {"file_id": H.FILE_ID, "project_id": H.PROJECT_ID}},
            }
        )
        data = resp.data
        self.assertNotIn("error", data)
        structured = H.validate_tool_success(data["result"], "feedstock_download_file", self.contract)
        rid = resp.header("x-request-id")
        self.assertEqual(structured["request_id"], rid)
        # HTTP 模式：传输层 /auth/me → 详情 → 取票；不重复 /auth/me
        self.assertEqual(
            [r.path for r in self.stack.center.requests],
            ["/api/v1/auth/me", "/api/v1/projects/detail", "/api/v1/files/fetch-ticket"],
        )
        for r in self.stack.center.requests:
            self.assertEqual(r.header("x-request-id"), rid)
        self.assertEqual(len(self.stack.connector.requests), 1)
        creq = self.stack.connector.requests[0]
        self.assertEqual(creq.header("authorization"), "Bearer " + H.TEST_TICKET)
        self.assertNotIn(H.TEST_PAT, json.dumps(creq.headers))
        saved = Path(structured["saved_path"])
        self.assertEqual(saved.parent, self.dl_dir)
        self.assertEqual(saved.read_bytes(), content)
        self.assertEqual(stat.S_IMODE(saved.stat().st_mode), 0o600)
        H.assert_text_clean(self, srv.logs(), "HTTP 模式下载日志")


class DownloadHashFailureTest(DownloadBase):
    def test_header_hash_mismatch_fails_without_creating_files(self):
        self.stack.connector.set_file(b"real-content\n", filename="annual-report.md")
        tampered = b"tampered-content\n"

        def reply(req):
            return H.Reply(
                200,
                [
                    ("Content-Type", "application/octet-stream"),
                    ("Content-Disposition", 'attachment; filename="annual-report.md"'),
                    ("X-Feedstock-Content-Hash", H.sha256_hex(tampered)),
                ],
                tampered,
            )

        self.set_connector_reply(reply)
        proc = self.start_stdio()
        err = self.download_err(proc, "mcp.download_hash_mismatch")
        self.assertTrue(err["message"], "错误应有安全说明")
        self.assert_no_files()
        self.assertNotIn("tampered-content", proc.stdout_bytes.decode("utf-8", "replace"))
        self.assertNotIn("tampered-content", proc.stderr_text)

    def test_actual_hash_mismatch_fails_and_cleans_temp_file(self):
        self.stack.connector.set_file(b"real-content\n", filename="annual-report.md")
        tampered = b"different-bytes-than-ticket\n"

        def reply(req):
            # 无响应头 hash，Content-Length 与实际字节一致；实际 SHA-256 与 ticket 不符
            return H.Reply(
                200,
                [
                    ("Content-Type", "application/octet-stream"),
                    ("Content-Disposition", 'attachment; filename="annual-report.md"'),
                    ("X-Request-Id", req.header("x-request-id") or ""),
                ],
                tampered,
            )

        self.set_connector_reply(reply)
        proc = self.start_stdio()
        err = self.download_err(proc, "mcp.download_hash_mismatch")
        self.assertTrue(err["message"])
        self.assert_no_files("hash 不匹配后不得留下最终文件或临时文件")
        self.assertNotIn("different-bytes", proc.stderr_text)

    def test_invalid_header_hash_format_is_hash_mismatch(self):
        self.stack.connector.set_file(b"content\n", filename="annual-report.md")
        for bad in ("not-hex", "a" * 63, "g" * 64):
            with self.subTest(bad=bad):
                self.set_connector_reply(
                    lambda req, bad=bad: H.Reply(
                        200,
                        [
                            ("Content-Type", "application/octet-stream"),
                            ("Content-Disposition", 'attachment; filename="annual-report.md"'),
                            ("X-Feedstock-Content-Hash", bad),
                        ],
                        b"content\n",
                    )
                )
                proc = self.start_stdio()
                self.download_err(proc, "mcp.download_hash_mismatch")
                self.assert_no_files()


class DownloadPathSafetyTest(DownloadBase):
    def test_traversal_content_disposition_rejected(self):
        self.stack.connector.set_file(b"escape-attempt\n", filename="safe.txt")
        cases = {
            "filename ../../": 'attachment; filename="../../escape.txt"',
            "filename* ..%2F..%2F": "attachment; filename*=UTF-8''..%2F..%2Fescape.txt",
            "filename* ..%5C..%5C": "attachment; filename*=UTF-8''..%5C..%5Cescape.txt",
            "filename 反斜杠分段": 'attachment; filename="..\\\\..\\\\escape.txt"',
            "filename 仅 ..": 'attachment; filename=".."',
            "filename 仅 .": 'attachment; filename="."',
            "filename* NUL": "attachment; filename*=UTF-8''a%00b.txt",
            "filename* 控制字符": "attachment; filename*=UTF-8''a%01b.txt",
            "保留临时名前缀": 'attachment; filename=".feedstock-tmp-evil"',
            "filename* 保留临时名前缀": "attachment; filename*=UTF-8''.feedstock-tmp-evil",
            "反斜杠空段": 'attachment; filename="a\\\\\\\\b.txt"',
            "反斜杠路径段 ..": 'attachment; filename="a\\\\..\\\\b.txt"',
        }
        for label, header in cases.items():
            with self.subTest(case=label):
                self.clean_downloads()
                self.connector_reply_with_headers([("Content-Disposition", header)], body=b"escape-attempt\n")
                proc = self.start_stdio()
                self.download_err(proc, "mcp.download_path_invalid")
                self.assert_no_files(f"{label}: 目录穿越/不安全文件名不得创建任何文件")
                # 下载目录外也不得出现逃逸文件
                self.assertFalse((self.dl_dir.parent / "escape.txt").exists(), f"{label}: 不得在下载目录外创建文件")
                self.assertFalse((self.tmp / "escape.txt").exists())
                self.assertFalse((self.tmp / "b.txt").exists())

    def test_center_path_with_dot_segments_stays_inside_download_dir(self):
        self.stack.connector.set_file(b"path-derived\n", filename="ignored.txt")
        cases = [
            ("../../etc/evil.txt", "evil.txt"),
            ("..\\..\\evil.txt", "evil.txt"),
            ("reports/../../", f"file-{H.FILE_ID}"),
            ("reports/plan.txt", "plan.txt"),
            ("reports/.feedstock-tmp-evil", f"file-{H.FILE_ID}"),
            ("reports/CON.txt", f"file-{H.FILE_ID}"),
        ]
        for center_path, expected in cases:
            with self.subTest(path=center_path):
                self.clean_downloads()
                self.file_path = center_path
                # Content-Disposition 只有 attachment 无 filename → 回退到中心 path 末段
                self.connector_reply_with_headers([("Content-Disposition", "attachment")], body=b"path-derived\n")
                proc = self.start_stdio()
                structured, _ = self.download(proc)
                self.assertEqual(structured["filename"], expected)
                self.assertEqual(structured["path"], center_path, "结果中保留中心侧 path 原值")
                saved = Path(structured["saved_path"])
                self.assertEqual(saved.parent, self.dl_dir, "任何 path 形态都不得逃逸下载目录")
                self.assertEqual(saved.name, expected)
                self.assertTrue(saved.is_file())
                self.assertFalse((self.dl_dir.parent / "evil.txt").exists())
                self.assertFalse((self.dl_dir / "etc").exists())
        self.clean_downloads()

    def test_filename_normalization_rules(self):
        self.stack.connector.set_file(b"name-normalization\n", filename="ignored.txt")
        cases = [
            ('attachment; filename="report.txt"', "report.txt", "reports/orig.md"),
            ("attachment; filename*=UTF-8''%E5%B9%B4%E5%BA%A6%E6%8A%A5%E5%91%8A.txt", "年度报告.txt", "reports/orig.md"),
            ('attachment; filename="a\\\\b.txt"', "b.txt", "reports/orig.md"),
            ('attachment; filename="report..pdf"', "report..pdf", "reports/orig.md"),
            ('attachment; filename="report.."', "report", "reports/orig.md"),
            ('attachment; filename="CON.txt"', "orig.md", "reports/orig.md"),
            ('attachment; filename="CON"', "plan.txt", "reports/plan.txt"),
            ('attachment; filename="CON"', f"file-{H.FILE_ID}", "reports/CON"),
            ("attachment; filename*=UTF-8''bad%FF.txt", "orig.md", "reports/orig.md"),
            ("attachment; filename*=UTF-8''" + quote("年" * 100 + ".txt", safe=""), "年" * 66, "reports/orig.md"),
            ('attachment; filename="  spaced.txt  "', "spaced.txt", "reports/orig.md"),
        ]
        for header, expected, center_path in cases:
            with self.subTest(header=header[:60], path=center_path):
                self.clean_downloads()
                self.file_path = center_path
                self.connector_reply_with_headers([("Content-Disposition", header)], body=b"name-normalization\n")
                proc = self.start_stdio()
                structured, _ = self.download(proc)
                self.assertEqual(structured["filename"], expected)
                self.assertEqual(structured["filename"].encode("utf-8").decode("utf-8"), expected)
                self.assertLessEqual(len(structured["filename"].encode("utf-8")), 200)
                saved = Path(structured["saved_path"])
                self.assertEqual(saved.parent, self.dl_dir)
                self.assertEqual(saved.name, expected)
                self.assertTrue(saved.is_file())
        self.clean_downloads()


class DownloadSizeAndFailureTest(DownloadBase):
    def test_empty_response_rules(self):
        proc = self.start_stdio()
        # 合法空文件：hash 为空字节摘要且 Content-Length 0 → 成功 0 字节
        self.stack.connector.set_file(b"", filename="empty.txt")
        structured, _ = self.download(proc)
        self.assertEqual(structured["bytes"], 0)
        self.assertEqual(structured["content_hash"], H.EMPTY_SHA256)
        saved = Path(structured["saved_path"])
        self.assertEqual(saved.read_bytes(), b"")
        self.assertEqual(stat.S_IMODE(saved.stat().st_mode), 0o600)
        self.assertEqual(self.dir_entries(), ["empty.txt"], "空文件成功后不得残留临时文件")
        self.clean_downloads()

        # 空响应但 ticket hash 非空 → hash mismatch，无文件
        self.stack.connector.set_file(b"nonempty", filename="empty.txt")
        self.ticket_hash = H.DEFAULT_HASH  # 期望非空内容，实际返回 0 字节
        self.config_empty_reply()
        self.download_err(proc, "mcp.download_hash_mismatch")
        self.assert_no_files()

    def config_empty_reply(self) -> None:
        def reply(req):
            return H.Reply(
                200,
                [
                    ("Content-Type", "application/octet-stream"),
                    ("Content-Disposition", 'attachment; filename="empty.txt"'),
                    ("X-Feedstock-Content-Hash", self.ticket_hash or self.stack.connector.content_hash),
                ],
                b"",
            )

        self.set_connector_reply(reply)

    def test_too_large_by_content_length_and_streaming(self):
        # 1) Content-Length 超限（--max-download-bytes 16）：预检拒绝，不创建临时文件
        self.stack.connector.set_file(b"0123456789abcdefX", filename="big.txt")  # 17 bytes
        proc = self.start_stdio(["--max-download-bytes", "16"])
        self.download_err(proc, "mcp.download_too_large")
        self.assert_no_files()
        # 2) 无 Content-Length（连接关闭界定）流式超限 → 读取中停止并清理
        self.stack.connector.set_file(b"0123456789abcdefX", filename="big.txt")
        self.connector_reply_with_headers(
            [("Content-Disposition", 'attachment; filename="big.txt"')],
            body=b"0123456789abcdefX",
            close=True,
            include_hash=True,
        )
        proc2 = self.start_stdio(["--max-download-bytes", "16"])
        self.download_err(proc2, "mcp.download_too_large")
        self.assert_no_files()

    def test_incomplete_response(self):
        content = b"0123456789abcdefghij"
        self.stack.connector.set_file(content, filename="partial.txt")

        def reply(req):
            # 声明 20 字节但只发送 10 字节后关闭连接
            return H.Reply(
                200,
                [
                    ("Content-Type", "application/octet-stream"),
                    ("Content-Disposition", 'attachment; filename="partial.txt"'),
                    ("X-Feedstock-Content-Hash", self.stack.connector.content_hash),
                    ("Content-Length", str(len(content))),
                ],
                content[:10],
                close=True,
            )

        self.set_connector_reply(reply)
        proc = self.start_stdio()
        self.download_err(proc, "mcp.download_incomplete")
        self.assert_no_files("截断响应不得留下最终文件或临时文件")

    def test_connector_offline_and_ticket_url_validation(self):
        # 连接器不可达（ticket connector_url 指向未监听端口）
        dead = H.free_port()
        self.stack.connector.set_file(b"offline\n", filename="annual-report.md")
        self.ticket_connector_url = f"https://127.0.0.1:{dead}/v1/files/content"
        proc = self.start_stdio()
        err = self.download_err(proc, "mcp.connector_unreachable")
        self.assertNotIn(str(dead), err["message"])
        self.assertNotIn("127.0.0.1", err["message"])
        self.assert_no_files()
        self.assertEqual(self.stack.connector.requests, [])

        # ticket 中 connector_url 非法 → mcp.center_invalid_response，不直连连接器
        for url in (
            "http://127.0.0.1:1/v1/files/content",
            "https://user:pass@127.0.0.1:1/v1/files/content",
            "https://127.0.0.1:1/v1/files/content#frag",
            f"https://127.0.0.1:1/v1/files/content?file_id={H.FILE_ID}",
            "",
        ):
            with self.subTest(url=url):
                self.ticket_connector_url = url
                err = self.download_err(proc, "mcp.center_invalid_response")
                self.assertNotIn("user:pass", json.dumps(err))
        self.assertEqual(self.stack.connector.requests, [])

    def test_connector_problem_and_invalid_response_mapping(self):
        self.stack.connector.set_file(b"x\n", filename="annual-report.md")
        proc = self.start_stdio()

        # 连接器 problem 透传 code 与 request_id
        self.set_connector_reply(
            lambda req: H.problem_reply(410, "ticket.expired", request_id="conn-rid-001", detail="The ticket has expired.", title="Ticket expired")
        )
        err = self.download_err(proc, "ticket.expired")
        self.assertEqual(err["request_id"], "conn-rid-001")
        self.assertEqual(err["message"], "The ticket has expired.")
        # 连接器请求携带 MCP 生成的 X-Request-Id；结果 request_id 以连接器 problem 返回值为准
        self.assertRegex(self.stack.connector.requests[-1].header("x-request-id") or "", r"^[A-Za-z0-9_.-]{1,128}$")

        self.set_connector_reply(
            lambda req: H.problem_reply(409, "ticket.used", request_id="conn-rid-002", detail="The ticket has already been used.")
        )
        err = self.download_err(proc, "ticket.used")
        self.assertEqual(err["request_id"], "conn-rid-002")
        self.assert_no_files()

        # 连接器非 problem 500 → mcp.connector_invalid_response，不泄露内部内容
        trace = "CONNECTOR-INTERNAL-TRACE-7721"
        self.set_connector_reply(lambda req: H.Reply(500, [("Content-Type", "text/plain")], trace.encode()))
        err = self.download_err(proc, "mcp.connector_invalid_response")
        self.assertNotIn(trace, json.dumps(err))
        self.assertNotIn(trace, proc.stderr_text)

        # 3xx 不跟随 → mcp.connector_invalid_response，且只请求一次连接器
        before = len(self.stack.connector.requests)
        self.set_connector_reply(lambda req: H.Reply(302, [("Location", "/v1/files/redirected")], b""))
        self.download_err(proc, "mcp.connector_invalid_response")
        self.assertEqual(len(self.stack.connector.requests), before + 1, "不得跟随连接器重定向")

        # 媒体类型/编码不符 → mcp.connector_invalid_response
        self.connector_reply_with_headers([("Content-Type", "text/plain")], body=b"x\n", include_type=False)
        self.download_err(proc, "mcp.connector_invalid_response")
        self.connector_reply_with_headers([("Content-Encoding", "gzip")], body=b"x\n")
        self.download_err(proc, "mcp.connector_invalid_response")
        self.assert_no_files()

    def test_ticket_response_validation(self):
        self.stack.connector.set_file(b"content\n", filename="annual-report.md")
        proc = self.start_stdio()
        base_ticket = H.ticket_obj(ticket=H.TEST_TICKET, file_id=H.FILE_ID, file_hash=self.stack.connector.content_hash, connector_url=self.stack.connector.fetch_url)
        bad_tickets = [
            {**base_ticket, "schema_version": "2"},
            {**base_ticket, "file_id": H.OTHER_FILE_ID},
            {**base_ticket, "file_hash": self.stack.connector.content_hash.upper()},
            {**base_ticket, "connector_url": "http://127.0.0.1:1/v1/files/content"},
            {k: v for k, v in base_ticket.items() if k != "expires_at"},
            {**base_ticket, "ticket": "short"},
            {**base_ticket, "expires_at": "not-a-date"},
        ]
        for bad in bad_tickets:
            with self.subTest(ticket=json.dumps({k: bad.get(k) for k in ("schema_version", "file_id", "file_hash", "connector_url")}, ensure_ascii=False)):
                self.ticket_override = bad
                self.download_err(proc, "mcp.center_invalid_response")
                self.assert_no_files()
                self.assertEqual(self.stack.connector.requests, [], "ticket 非法时不得直连连接器")
        self.ticket_override = None
        # 中心工具错误：连接器离线（ticket 签发阶段）透传
        self.stack.center.on(
            "/api/v1/files/fetch-ticket",
            lambda req: H.problem_reply(503, "connector.offline", request_id="center-ticket-rid-3", detail="The connector is offline."),
        )
        err = self.download_err(proc, "connector.offline")
        self.assertEqual(err["request_id"], "center-ticket-rid-3")
        self.assertEqual(self.stack.connector.requests, [])

    def test_file_not_in_visible_files_returns_local_not_found(self):
        self.stack.connector.set_file(b"hidden\n", file_id=H.OTHER_FILE_ID, filename="hidden.txt")
        # 详情只返回 FILE_ID，不包含请求的 OTHER_FILE_ID
        self.detail_files_override = [H.file_obj(file_id=H.FILE_ID, path="reports/visible.md")]
        proc = self.start_stdio()
        self.stack.center.clear_requests()
        err = self.download_err(proc, "resource.not_found", file_id=H.OTHER_FILE_ID)
        self.assertNotIn(H.OTHER_FILE_ID, err["message"], "不得泄露文件是否存在于其他项目")
        self.assertEqual(len(self.stack.center.requests_for("/api/v1/projects/detail")), 1)
        self.assertEqual(self.stack.center.requests_for("/api/v1/files/fetch-ticket"), [], "文件不在可见列表时不应取票")
        self.assertEqual(self.stack.connector.requests, [], "文件不在可见列表时不应直连连接器")
        # request_id 为本次本地调用的 ID（与详情请求一致）
        self.assertEqual(err["request_id"], self.stack.center.requests_for("/api/v1/projects/detail")[0].header("x-request-id"))
        self.assert_no_files()

    def test_target_conflict_directory_and_symlink(self):
        self.stack.connector.set_file(b"conflict-content\n", filename="annual-report.md")
        proc = self.start_stdio()
        # 目标为目录 → mcp.download_write_failed，不修改目录
        target_dir = self.dl_dir / "annual-report.md"
        target_dir.mkdir()
        err = self.download_err(proc, "mcp.download_write_failed")
        self.assertTrue(target_dir.is_dir(), "既有目录不得被替换")
        self.assertEqual(list(target_dir.iterdir()), [])
        self.assertEqual(self.dir_entries(), ["annual-report.md"])
        shutil.rmtree(target_dir)

        # 目标为符号链接 → 拒绝替换、不跟随；目录外目标不被修改
        outside = self.tmp / "outside-target.txt"
        outside.write_text("outside-original", encoding="utf-8")
        link = self.dl_dir / "annual-report.md"
        link.symlink_to(outside)
        err = self.download_err(proc, "mcp.download_write_failed")
        self.assertTrue(link.is_symlink(), "符号链接不得被替换/跟随")
        self.assertEqual(outside.read_text(encoding="utf-8"), "outside-original")
        self.assertEqual(self.dir_entries(), ["annual-report.md"])
        self.assertEqual(list(self.dl_dir.glob(".feedstock-tmp-*")), [], "失败不得留下临时文件")
        self.assertNotIn(str(self.dl_dir), err["message"], "错误不得泄露下载目录路径")
        link.unlink()


if __name__ == "__main__":
    unittest.main()
