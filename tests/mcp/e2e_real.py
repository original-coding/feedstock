#!/usr/bin/env python3
"""MCP 实栈端到端验证驱动（由 scripts/e2e-mcp.sh 调用）。

在独立临时演示部署上，使用真实中心、真实连接器与真实 ticket：
  1. 为演示账号（lina）签发临时 PAT（不打印、写入 0600 文件、登记为扫描秘密）；
  2. 启动真实构建的 feedstock-mcp（stdio），校验 initialize/tools/list 契约；
  3. 检索 → 项目详情 → 以当前用户申请 L2 文件 fetch_raw（pending，并经中心 API 复核）→
     请求 L1 public 文件 ticket 并从真实连接器下载，校验落盘、权限与 SHA-256；
  4. 负向权限验证（hidden 项目/文件安全返回 resource.not_found）；
  5. 读取 MCP stdout/stderr、中心 compose 日志与连接器容器日志，扫描 PAT、ticket、
     密码、连接器凭据、JWT 密钥与原文标记；只输出类别/数量，不输出秘密。

退出码：0 全部通过；1 存在失败；2 前置条件/参数错误。输出与 report.json 均不含秘密。
"""
from __future__ import annotations

import argparse
import hashlib
import json
import os
import re
import stat
import subprocess
import sys
import urllib.parse
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "tests" / "e2e"))
sys.path.insert(0, str(ROOT / "tests" / "mcp"))

import e2e_common as ec  # noqa: E402
import harness as H  # noqa: E402

_LIKE_SECRET_PATTERNS = [
    re.compile(r"fspat_[A-Za-z0-9_-]{8,}"),
    re.compile(r"fsc_[A-Za-z0-9_-]{8,}"),
    re.compile(r"fst_[A-Za-z0-9_-]{8,}"),
    re.compile(r"fsr_[A-Za-z0-9_-]{8,}"),
    re.compile(r"fss_[A-Za-z0-9_-]{8,}"),
    re.compile(r"Bearer\s+\S+", re.IGNORECASE),
]


def safe(text: str) -> str:
    """输出诊断前脱敏：已登记秘密 + 常见 token 模式（避免失败信息泄露）。"""
    out = H.redact_secrets(str(text))
    for rx in _LIKE_SECRET_PATTERNS:
        out = rx.sub("<redacted>", out)
    return out


def expect(cond, msg: str) -> None:
    if not cond:
        raise AssertionError(msg)


def expect_eq(actual, expected, label: str) -> None:
    if actual != expected:
        raise AssertionError(f"{label}: 期望 {expected!r}，实际 {actual!r}")


def expect_in(actual, allowed, label: str) -> None:
    if actual not in allowed:
        raise AssertionError(f"{label}: 期望属于 {sorted(map(str, allowed))!r}，实际 {actual!r}")


def sha256_file(path: Path) -> str:
    h = hashlib.sha256()
    with open(path, "rb") as f:
        for chunk in iter(lambda: f.read(1024 * 1024), b""):
            h.update(chunk)
    return h.hexdigest()


def read_env_file(path: Path) -> dict[str, str]:
    out: dict[str, str] = {}
    if not path.is_file():
        return out
    for line in path.read_text(encoding="utf-8", errors="replace").splitlines():
        line = line.strip()
        if not line or line.startswith("#") or "=" not in line:
            continue
        k, v = line.split("=", 1)
        out[k.strip()] = v.strip()
    return out


def mint_pat(base: str, origin: str, ca: str, username: str, password: str, name: str) -> str:
    """登录 → PKCE → /pats/create；返回 PAT 明文（只写入 0600 文件与扫描登记，不打印）。"""
    c = ec.Client(base, origin, ca, name="e2e-mcp-mint")
    r = c.call("POST", "/auth/login", json_body={"username": username, "password": password}, origin=True)
    expect(r.status == 200, f"登录失败 HTTP {r.status} code={r.code}")
    expect(not (r.data or {}).get("password_change_required"), "演示账号仍处于强制改密状态，无法签发 PAT")
    verifier, challenge = ec.pkce_pair()
    redirect = origin + "/oauth/callback"
    state_param = "st-e2e-mcp"
    ra = c.call(
        "GET",
        "/oauth/authorize",
        query={
            "response_type": "code",
            "client_id": "feedstock-web",
            "redirect_uri": redirect,
            "code_challenge": challenge,
            "code_challenge_method": "S256",
            "state": state_param,
        },
        follow=False,
    )
    expect(ra.status == 302, f"authorize 失败 HTTP {ra.status} code={ra.code}")
    loc = ra.headers.get("Location") or ""
    qs = urllib.parse.parse_qs(urllib.parse.urlparse(loc).query)
    code = qs.get("code", [""])[0]
    expect(bool(code), "authorize 未返回 code")
    rt = c.call(
        "POST",
        "/oauth/token",
        form={
            "grant_type": "authorization_code",
            "code": code,
            "client_id": "feedstock-web",
            "redirect_uri": redirect,
            "code_verifier": verifier,
        },
        origin=True,
    )
    expect(rt.status == 200, f"token 失败 HTTP {rt.status} code={rt.code}")
    token = (rt.data or {}).get("access_token")
    expect(bool(token), "token 响应缺少 access_token")
    rp = c.call("POST", "/pats/create", json_body={"name": name, "expires_in_days": 1}, bearer=token)
    expect(rp.status == 201, f"创建 PAT 失败 HTTP {rp.status} code={rp.code}")
    pat = (rp.data or {}).get("token")
    expect(bool(pat), "PAT 响应缺少 token")
    return pat


def collect_compose_logs(target: Path, project: str, timeout: float = 180.0) -> str:
    env_file = target / "app" / "tmp" / "compose.env"
    compose_file = target / "app" / "docker" / "compose.yaml"
    cmd = ["docker", "compose", "-p", project, "--env-file", str(env_file), "-f", str(compose_file), "logs", "--no-color"]
    proc = subprocess.run(cmd, capture_output=True, text=True, timeout=timeout, env=ec.docker_env())
    if proc.returncode != 0:
        raise RuntimeError(f"docker compose logs 失败（rc={proc.returncode}）")
    return (proc.stdout or "") + (proc.stderr or "")


def collect_connector_logs(containers: list[str], timeout: float = 120.0) -> dict[str, str]:
    out: dict[str, str] = {}
    for name in containers:
        proc = subprocess.run(["docker", "logs", name], capture_output=True, text=True, timeout=timeout, env=ec.docker_env())
        if proc.returncode != 0:
            raise RuntimeError(f"docker logs {name} 失败（rc={proc.returncode}）")
        out[name] = (proc.stdout or "") + (proc.stderr or "")
    return out


class Runner:
    def __init__(self, args: argparse.Namespace):
        self.args = args
        self.run_dir = Path(args.run_dir)
        self.target = Path(args.target)
        self.info_path = Path(args.demo_info)
        self.info = json.loads(self.info_path.read_text(encoding="utf-8"))
        self.contract = H.load_contract()
        self.base = str(self.info["base_url"]).rstrip("/")
        ca = Path(str(self.info.get("ca_cert") or ""))
        if not ca.is_file():
            ca = self.target / "app" / "docker" / "certs" / "test-ca.crt"
        self.ca = ca
        self.downloads = self.run_dir / "downloads"
        self.pat_file = self.run_dir / "pat-lina"
        self.proc: H.MCPStdio | None = None
        self.checks: list[dict] = []
        self.mcp_stdout = ""
        self.mcp_stderr = ""
        self.mcp_exit: int | None = None
        self.scan: dict = {}
        self.raw_markers: list[str] = []
        self.downloaded_text = ""
        self.req_id = 10
        self.lina_user_id = self.info["accounts"]["lina"]["user_id"]
        self.central: ec.Client | None = None

    # --- 基础 ---
    def check(self, name: str, fn) -> None:
        try:
            fn()
        except Exception as exc:  # noqa: BLE001
            msg = safe(f"{type(exc).__name__}: {exc}")
            self.checks.append({"name": name, "ok": False, "detail": msg})
            print(f"[FAIL] {name}: {msg}", flush=True)
            raise
        self.checks.append({"name": name, "ok": True, "detail": ""})
        print(f"[PASS] {name}", flush=True)

    def next_id(self) -> int:
        self.req_id += 1
        return self.req_id

    def call(self, tool: str, args: dict) -> dict:
        assert self.proc is not None
        resp = self.proc.call_tool(tool, args, req_id=self.next_id(), timeout=60.0)
        expect("error" not in resp, f"{tool} 返回 JSON-RPC error（{resp.get('error', {}).get('code')}）")
        expect(isinstance(resp.get("result"), dict), f"{tool} 缺少 result")
        return resp["result"]

    def call_ok(self, tool: str, args: dict) -> dict:
        result = self.call(tool, args)
        try:
            return H.validate_tool_success(result, tool, self.contract)
        except AssertionError as exc:
            raise AssertionError(f"{tool} 结果不符合契约: {exc}") from exc

    def call_err(self, tool: str, args: dict, code: str) -> dict:
        result = self.call(tool, args)
        try:
            err = H.validate_tool_error(result, self.contract)
        except AssertionError as exc:
            raise AssertionError(f"{tool} 错误结果不符合契约: {exc}") from exc
        expect_eq(err["code"], code, f"{tool} 错误码")
        return err

    # --- 准备 ---
    def prepare(self) -> None:
        expect(self.info_path.is_file(), f"未找到 demo-info.json: {self.info_path}")
        expect(self.ca.is_file(), f"未找到 CA 证书: {self.ca}")
        self.downloads.mkdir(parents=True, exist_ok=True)
        os.chmod(self.downloads, 0o700)

        # 登记扫描秘密（只登记，不输出）
        for acct in self.info.get("accounts", {}).values():
            H.register_secret("passwords", acct.get("password"))
        for conn in self.info.get("connectors", {}).values():
            cfg_path = Path(str(conn.get("config_path") or ""))
            if cfg_path.is_file():
                try:
                    cfg = json.loads(cfg_path.read_text(encoding="utf-8"))
                    H.register_secret("connector_credentials", cfg.get("credential"))
                except Exception:  # noqa: BLE001
                    pass
        compose_env = read_env_file(self.target / "app" / "tmp" / "compose.env")
        H.register_secret("jwt_secret", compose_env.get("JWT_SECRET"))
        H.register_secret("passwords", compose_env.get("ADMIN_INITIAL_PASSWORD"))

        # 中心健康检查
        self.central = ec.Client(self.base, self.base, str(self.ca), name="e2e-mcp-center")
        r = self.central.call("GET", "/health")
        expect(r.status == 200 and (r.data or {}).get("status") == "ok", f"中心健康检查失败 HTTP {r.status} code={r.code}")

        # 为 lina 签发临时 PAT（只落 0600 文件 + 登记扫描）
        acct = self.info["accounts"]["lina"]
        pat = mint_pat(self.base, self.base, str(self.ca), acct["username"], acct["password"], "e2e-mcp")
        H.register_secret("pats", pat)
        self.pat_file.write_text(pat + "\n", encoding="utf-8")
        os.chmod(self.pat_file, 0o600)
        self.central.set_bearer(pat)
        me = self.central.call("POST", "/auth/me")
        expect(me.status == 200 and (me.data or {}).get("user_id") == self.lina_user_id, "PAT 用户与演示账号 lina 不一致")

        # 启动真实 MCP 二进制（stdio）
        self.proc = H.MCPStdio(
            Path(self.args.mcp_bin),
            [
                "--center-url", self.base,
                "--download-dir", str(self.downloads),
                "--ca-file", str(self.ca),
                "--pat-file", str(self.pat_file),
            ],
        ).start()

    def run(self) -> None:
        assert self.proc is not None
        contract = self.contract

        # 1) initialize + tools/list 契约
        init = self.proc.initialize(req_id=1)
        expect("result" in init, "initialize 失败")
        self.check(
            "initialize 与 server.json 契约一致",
            lambda: expect_eq(init["result"], contract["server"]["initialize_result"], "initialize.result"),
        )
        self.proc.notify("notifications/initialized")
        listing = self.proc.request("tools/list", req_id=2)
        self.check(
            "tools/list 与 spec/mcp/tools.json 逐值一致",
            lambda: (
                expect("result" in listing, "tools/list 失败"),
                expect_eq(listing["result"].get("tools"), contract["tools"]["tools"], "tools/list.tools"),
                expect("nextCursor" not in listing["result"], "tools/list 不得分页"),
            ),
        )

        state: dict = {}

        # 2) 检索：q=编码规范（keyword）→ 项目/文件 + 溯源；过滤与可见性
        def step_search() -> None:
            page = self.call_ok("feedstock_search_projects", {"q": "编码规范", "search_mode": "keyword", "top_k": 10})
            expect(len(page["items"]) > 0, "检索结果为空")
            for item in page["items"]:
                for key in ("connector_id", "connector_online", "project_max_classification", "owner", "updated_at", "access_summary"):
                    expect(key in item, f"项目卡片缺少溯源字段 {key}")
                expect(item["access_summary"] in ("direct", "partial", "requestable"), "access_summary 非法")
            rd = [i for i in page["items"] if i["project_name"] == "研发知识库"]
            expect(len(rd) >= 1, "keyword 检索“编码规范”未命中“研发知识库”")
            card = rd[0]
            matched = [m for m in card["matched_files"] if m["path"] == "规范/编码规范.md"]
            expect(len(matched) == 1, "检索结果缺少 研发知识库/规范/编码规范.md 匹配文件")
            mf = matched[0]
            for key in ("file_id", "path", "summary", "content_hash", "classification", "discoverability", "access_status", "updated_at", "matched_by"):
                expect(key in mf, f"匹配文件缺少溯源字段 {key}")
            expect_eq(mf["classification"], "L1", "编码规范密级")
            expect_eq(mf["discoverability"], "public", "编码规范可见性")
            expect_eq(mf["access_status"], "direct", "lina 对 L1 public 文件访问状态")
            demo_hash = self.info["projects"]["rd"]["files"]["规范/编码规范.md"]["content_hash"]
            expect_eq(mf["content_hash"], demo_hash, "检索 hash 与演示数据一致")
            expect_eq(card["connector_id"], self.info["connectors"]["wangqiang"]["connector_id"], "检索来源连接器")
            expect(card["connector_online"] is True, "研发知识库连接器应在线")
            state["project_id"] = card["project_id"]
            state["file_id"] = mf["file_id"]
            state["content_hash"] = mf["content_hash"]
            state["connector_id"] = card["connector_id"]

            # 过滤：classification=L2 命中含 L2 的项目，排除纯 L1 研发知识库；hidden 项目不可见
            l2 = self.call_ok("feedstock_search_projects", {"classification": "L2", "top_k": 20})
            l2_names = [i["project_name"] for i in l2["items"]]
            expect("运营周会" in l2_names, "classification=L2 过滤应命中运营周会")
            expect("研发知识库" not in l2_names, "classification=L2 过滤不应命中纯 L1 研发知识库")
            expect("高管驾驶舱" not in l2_names, "lina 不应看到 hidden 项目高管驾驶舱")
            # q 检索也不应泄露 hidden 项目
            hidden = self.call_ok("feedstock_search_projects", {"q": "高管驾驶舱", "search_mode": "keyword", "top_k": 10})
            expect(all(i["project_name"] != "高管驾驶舱" for i in hidden["items"]), "检索不应泄露 hidden 项目")

        self.check("检索：q/过滤/分页映射、溯源字段与可见性（真实中心）", step_search)

        # 3) 项目详情
        def step_detail() -> None:
            detail = self.call_ok("feedstock_get_project", {"project_id": state["project_id"]})
            expect_eq(detail["project_name"], "研发知识库", "项目名称")
            expect_eq(detail["project_id"], state["project_id"], "project_id")
            expect_eq(detail["connector_id"], state["connector_id"], "详情连接器与检索卡片一致")
            expect(detail["connector_online"] is True, "详情连接器在线状态")
            for key in ("project_max_classification", "owner", "discoverability", "updated_at", "files"):
                expect(key in detail, f"项目详情缺少字段 {key}")
            files = {f["path"]: f for f in detail["files"]}
            expect("规范/编码规范.md" in files, "详情缺少 规范/编码规范.md")
            f = files["规范/编码规范.md"]
            expect_eq(f["file_id"], state["file_id"], "详情 file_id 与检索一致")
            expect_eq(f["content_hash"], state["content_hash"], "详情 content_hash 与检索一致")
            expect_eq(f["classification"], "L1", "详情密级")
            expect_eq(f["discoverability"], "public", "详情可见性")
            expect_eq(f["access_status"], "direct", "详情访问状态")
            for key in ("path", "summary", "content_hash", "classification", "discoverability", "access_status", "updated_at"):
                expect(key in f, f"文件缺少溯源字段 {key}")
            state["detail"] = detail
            state["detail_file"] = f

        self.check("项目详情：可见文件与溯源字段（真实中心）", step_detail)

        # 4) 申请访问：以当前用户申请 L2 文件 fetch_raw → pending，并经中心 API 复核
        def step_request_access() -> None:
            case = self.info["projects"]["case"]
            delivery = case["files"]["方案/交付手册.md"]
            purpose = "端到端验证：申请客户案例交付手册取数权限（自动化测试）"
            g = self.call_ok(
                "feedstock_request_access",
                {
                    "resource_type": "file",
                    "resource_id": delivery["file_id"],
                    "action": "fetch_raw",
                    "purpose": purpose,
                    "expires_in_days": 7,
                },
            )
            expect_eq(g["state"], "pending", "普通访问申请状态应为 pending")
            expect_eq(g["subject"], {"type": "user", "id": self.lina_user_id}, "受益人应为当前 PAT 用户 lina")
            expect_eq(g["resources"], [{"type": "file", "id": delivery["file_id"]}], "申请资源")
            expect_eq(g["action"], "fetch_raw", "申请动作")
            expect_eq(g["purpose"], purpose, "用途应原样保留")
            expect(bool(g.get("created_at")), "缺少 created_at")
            expect(bool(g.get("expires_at")), "pending 结果应带待审批过期时间")
            expect(bool(g.get("grant_id")), "缺少 grant_id")
            # 独立通过中心 API 复核：lina 的 pending 列表应包含该 grant
            assert self.central is not None
            r = self.central.call("POST", "/grants/list", query={"state": "pending", "resource_id": delivery["file_id"]})
            expect(r.status == 200 and isinstance(r.data, list), f"中心授权列表查询失败 HTTP {r.status} code={r.code}")
            found = [x for x in r.data if x.get("grant_id") == g["grant_id"]]
            expect(len(found) == 1, "中心 /grants/list 未返回本次 pending 申请")
            expect_eq(found[0]["state"], "pending", "中心侧申请状态")
            expect_eq(found[0]["subject"], {"type": "user", "id": self.lina_user_id}, "中心侧受益人")
            # 项目详情中的访问状态应体现 pending
            d2 = self.call_ok("feedstock_get_project", {"project_id": case["project_id"]})
            f2 = [f for f in d2["files"] if f["path"] == "方案/交付手册.md"]
            expect(len(f2) == 1, "客户成功案例库详情缺少交付手册")
            expect_eq(f2[0]["access_status"], "pending", "申请后交付手册访问状态应为 pending")
            state["grant_id"] = g["grant_id"]

        self.check("申请访问：当前用户提交 L2 文件 fetch_raw → pending 且中心侧复核（真实中心）", step_request_access)

        # 5) 下载 L1 public 文件：真实 ticket + 真实连接器 + SHA-256 校验
        def step_download() -> None:
            res = self.call_ok("feedstock_download_file", {"file_id": state["file_id"], "project_id": state["project_id"]})
            detail = state["detail"]
            df = state["detail_file"]
            expect_eq(res["file_id"], state["file_id"], "下载结果 file_id")
            expect_eq(res["project_id"], state["project_id"], "下载结果 project_id")
            expect_eq(res["project_name"], "研发知识库", "下载结果项目名")
            expect_eq(res["connector_id"], state["connector_id"], "下载结果连接器")
            expect_eq(res["owner"], detail["owner"], "下载结果所有者")
            expect_eq(res["path"], "规范/编码规范.md", "下载结果中心侧路径")
            expect_eq(res["classification"], "L1", "下载结果密级")
            expect_eq(res["discoverability"], "public", "下载结果可见性")
            expect_eq(res["access_status"], "direct", "下载结果访问状态")
            expect_eq(res["updated_at"], df["updated_at"], "下载结果更新时间快照")
            expect(res["connector_online"] is True, "下载结果连接器在线快照")
            expect_eq(res["content_hash"], state["content_hash"], "下载结果 hash 与检索/详情一致")
            expect_eq(res["filename"], "编码规范.md", "文件名应由中心 path 末段归一化")
            expect(res["bytes"] > 0, "下载字节数应为正")

            saved = Path(res["saved_path"])
            dl_dir = self.downloads.resolve()
            expect(saved.is_absolute(), "saved_path 应为绝对路径")
            expect_eq(saved.parent, dl_dir, "saved_path 必须位于下载目录内")
            expect(saved.is_file(), "下载文件未落盘")
            actual = saved.read_bytes()
            expect_eq(len(actual), res["bytes"], "落盘字节数")
            expect_eq(H.sha256_hex(actual), res["content_hash"], "落盘内容 SHA-256 与结果 hash 一致")
            demo_hash = self.info["projects"]["rd"]["files"]["规范/编码规范.md"]["content_hash"]
            expect_eq(res["content_hash"], demo_hash, "下载 hash 与演示数据独立真值一致")
            expect_eq(stat.S_IMODE(saved.stat().st_mode), 0o600, "最终文件权限必须为 0600")
            expect_eq(stat.S_IMODE(dl_dir.stat().st_mode), 0o700, "下载目录权限必须为 0700")
            expect_eq(sorted(p.name for p in dl_dir.iterdir()), ["编码规范.md"], "下载目录不得残留临时文件")
            expect(actual.startswith("# 编码规范".encode("utf-8")), "下载内容应为真实演示文件原文")

            # 原文不得出现在工具结果 / stdout / stderr；原文行登记为扫描标记
            text = actual.decode("utf-8")
            self.downloaded_text = text
            expect(text not in json.dumps(res, ensure_ascii=False), "工具结果不得包含原文")
            H.register_secret("raw_markers", text if len(text) >= 16 else None)
            for line in text.splitlines():
                line = line.strip()
                if len(line) >= 16:
                    H.register_secret("raw_markers", line)
                    self.raw_markers.append(line)
            self.download_summary = {
                "filename": res["filename"],
                "bytes": res["bytes"],
                "content_hash": res["content_hash"],
                "sha256_verified": True,
                "permission_ok": True,
                "saved_in_download_dir": True,
            }

        self.check("下载：真实 ticket + 真实连接器下载 L1 public 文件并校验 SHA-256/权限/溯源", step_download)

        # 6) 权限边界：hidden 项目/文件安全返回 resource.not_found，不泄露存在性
        def step_negative() -> None:
            exec_proj = self.info["projects"]["exec"]
            exec_file = exec_proj["files"]["经营/月度分析.md"]
            err1 = self.call_err("feedstock_get_project", {"project_id": exec_proj["project_id"]}, "resource.not_found")
            expect(exec_proj["project_id"] not in err1["message"], "不可见项目错误不得回显资源 ID")
            expect(exec_proj["name"] not in err1["message"], "不可见项目错误不得回显项目名称")
            err2 = self.call_err(
                "feedstock_download_file",
                {"file_id": exec_file["file_id"], "project_id": exec_proj["project_id"]},
                "resource.not_found",
            )
            expect(exec_file["file_id"] not in err2["message"], "不可见文件错误不得回显文件 ID")
            err3 = self.call_err(
                "feedstock_request_access",
                {"resource_type": "file", "resource_id": exec_file["file_id"], "action": "fetch_raw", "purpose": "越权申请验证"},
                "resource.not_found",
            )
            expect(exec_file["file_id"] not in err3["message"], "不可见资源申请错误不得回显资源 ID")
            expect_eq(sorted(p.name for p in self.downloads.iterdir()), ["编码规范.md"], "越权下载不得落盘任何文件")

        self.check("权限边界：hidden 项目/文件检索不可见且详情/申请/下载安全返回 resource.not_found", step_negative)

    def finish_mcp(self) -> None:
        if self.proc is not None:
            try:
                self.mcp_exit = self.proc.close()
            except Exception:  # noqa: BLE001
                self.proc.kill()
                self.mcp_exit = -1
            self.mcp_stdout = self.proc.stdout_bytes.decode("utf-8", "replace")
            self.mcp_stderr = self.proc.stderr_text
            self.proc = None
        (self.run_dir / "mcp.stdout").write_text(self.mcp_stdout, encoding="utf-8")
        (self.run_dir / "mcp.stderr").write_text(self.mcp_stderr, encoding="utf-8")

    def scan_logs(self) -> bool:
        """收集并扫描 MCP 输出、中心与连接器日志；只输出类别/数量。返回是否干净。"""
        texts: dict[str, str] = {"mcp.stdout": self.mcp_stdout, "mcp.stderr": self.mcp_stderr}
        try:
            texts["center.log"] = collect_compose_logs(self.target, self.args.project)
        except Exception as exc:  # noqa: BLE001
            texts["center.log"] = ""
            self.scan["collect_error"] = safe(str(exc))
        containers = [c.get("container") for c in self.info.get("connectors", {}).values() if c.get("container")]
        try:
            for name, text in collect_connector_logs(containers).items():
                texts[f"connector[{name}].log"] = text
        except Exception as exc:  # noqa: BLE001
            self.scan["collect_error_connector"] = safe(str(exc))
        per_source: dict[str, dict[str, int]] = {}
        total: dict[str, int] = {}
        for name, text in texts.items():
            counts = H.scan_text(text)
            per_source[name] = counts
            for k, v in counts.items():
                total[k] = total.get(k, 0) + v
        self.scan.update(
            {
                "sources": sorted(texts.keys()),
                "total": total,
                "per_source": per_source,
                "clean": not total and "collect_error" not in self.scan and "collect_error_connector" not in self.scan,
                "raw_marker_count": len(self.raw_markers),
                "connector_containers": containers,
            }
        )
        return bool(self.scan["clean"])

    def run_all(self) -> int:
        failure: str | None = None
        try:
            self.prepare()
            self.run()
        except Exception as exc:  # noqa: BLE001
            failure = safe(f"{type(exc).__name__}: {exc}")
        finally:
            try:
                self.finish_mcp()
            except Exception:  # noqa: BLE001
                pass

        # MCP stdout 仅协议消息
        protocol_problem: str | None = None
        try:
            lines = [ln for ln in self.mcp_stdout.split("\n") if ln.strip()]
            expect(len(lines) > 0, "MCP stdout 为空（应有协议响应）")
            for i, line in enumerate(lines):
                obj = json.loads(line)
                expect(isinstance(obj, dict) and obj.get("jsonrpc") == "2.0", f"stdout 第 {i + 1} 行不是 JSON-RPC 2.0")
                expect("result" in obj or "error" in obj, f"stdout 第 {i + 1} 行缺少 result/error")
            expect_eq(self.mcp_exit, 0, "MCP EOF 退出码")
        except Exception as exc:  # noqa: BLE001
            protocol_problem = safe(str(exc))
            self.checks.append({"name": "MCP stdout 仅协议消息且 EOF 退出 0", "ok": False, "detail": protocol_problem})
            print(f"[FAIL] MCP stdout 仅协议消息且 EOF 退出 0: {protocol_problem}", flush=True)
        else:
            self.checks.append({"name": "MCP stdout 仅协议消息且 EOF 退出 0", "ok": True, "detail": ""})
            print("[PASS] MCP stdout 仅协议消息且 EOF 退出 0", flush=True)

        clean = self.scan_logs()
        if clean:
            self.checks.append({"name": "日志敏感扫描（MCP stdout/stderr、中心与连接器日志）", "ok": True, "detail": ""})
            print(
                f"[PASS] 日志敏感扫描：未命中 PAT/ticket/密码/连接器凭据/JWT/原文标记（已知秘密 "
                f"{sum(len(v) for v in H.registered_secrets().values())} 条，来源 {len(self.scan['sources'])} 个）",
                flush=True,
            )
        else:
            counts = self.scan.get("total", {})
            detail = f"命中类别/数量: {counts}"
            if "collect_error" in self.scan:
                detail += f"; 中心日志收集失败: {self.scan['collect_error']}"
            if "collect_error_connector" in self.scan:
                detail += f"; 连接器日志收集失败: {self.scan['collect_error_connector']}"
            self.checks.append({"name": "日志敏感扫描（MCP stdout/stderr、中心与连接器日志）", "ok": False, "detail": detail})
            print(f"[FAIL] 日志敏感扫描: {detail}", flush=True)

        # 原文标记不得出现在 MCP stdout/stderr（成功结果只含元数据）
        if self.mcp_stdout or self.mcp_stderr:
            marker_hits = []
            for marker in self.raw_markers:
                if marker and (marker in self.mcp_stdout or marker in self.mcp_stderr):
                    marker_hits.append(marker)
            if marker_hits:
                self.checks.append({"name": "MCP 输出不包含下载原文", "ok": False, "detail": f"命中原文标记 {len(marker_hits)} 条"})
                print(f"[FAIL] MCP 输出不包含下载原文: 命中原文标记 {len(marker_hits)} 条", flush=True)
                clean = False
            elif self.downloaded_text:
                self.checks.append({"name": "MCP 输出不包含下载原文", "ok": True, "detail": ""})
                print("[PASS] MCP 输出不包含下载原文", flush=True)

        ok = failure is None and protocol_problem is None and clean and all(c["ok"] for c in self.checks)
        report = {
            "ok": ok,
            "base_url": self.base,
            "project": self.args.project,
            "checks": self.checks,
            "download": self._download_summary(),
            "scan": self.scan,
            "failure": failure,
        }
        (self.run_dir / "report.json").write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
        if failure:
            print(f"[FAIL] 实栈流程中止: {failure}", flush=True)
        passed = sum(1 for c in self.checks if c["ok"])
        print(f"实栈结果: {'通过' if ok else '失败'}（{passed}/{len(self.checks)} 项通过）", flush=True)
        return 0 if ok else 1

    def _download_summary(self) -> dict:
        return getattr(self, "download_summary", {}) or {}


def parse_args(argv: list[str]) -> argparse.Namespace:
    ap = argparse.ArgumentParser(description="feedstock MCP 实栈端到端验证驱动")
    ap.add_argument("--demo-info", required=True, help="演示部署生成的 demo-info.json")
    ap.add_argument("--mcp-bin", required=True, help="feedstock-mcp 二进制路径")
    ap.add_argument("--run-dir", required=True, help="运行产物目录（日志/下载/报告）")
    ap.add_argument("--target", required=True, help="独立演示部署目录")
    ap.add_argument("--project", required=True, help="独立演示 Compose 项目名")
    ap.add_argument("--center-port", required=True, type=int)
    ap.add_argument("--connector-ports", required=True)
    return ap.parse_args(argv)


def main(argv: list[str]) -> int:
    args = parse_args(argv)
    run_dir = Path(args.run_dir)
    run_dir.mkdir(parents=True, exist_ok=True)
    runner = Runner(args)
    return runner.run_all()


if __name__ == "__main__":
    try:
        sys.exit(main(sys.argv[1:]))
    except SystemExit:
        raise
    except Exception as exc:  # noqa: BLE001
        print(f"e2e_real: 未预期错误: {safe(f'{type(exc).__name__}: {exc}')}", file=sys.stderr)
        sys.exit(2)
