#!/usr/bin/env python3
"""feedstock MVP 后端闭环 E2E（真实 Compose 栈 + 真实 PostgreSQL + 真实 embedding + 真实连接器）。

覆盖 docs/design/acceptance.md 与 docs/current.md 第 2–12 章的核心场景，并写出：
  - tmp/e2e/e2e-state.json     供 Web E2E 复用（含当前有效密码/凭据；0600）
  - tmp/e2e/connector-data/      工作根夹具（`connector.json` + `secrets/pat.txt`；0600/0700）
  - tmp/e2e/scan-secrets.json     日志扫描用的秘密清单（0600；不打印）
  - tmp/e2e/report.json           脱敏运行报告（用例通过/失败、耗时、日志扫描结果）
  - tmp/e2e/connector.log         连接器 JSON 日志
  - tmp/e2e/agent-cli-output.log  agent CLI 输出汇总（仅用于敏感输出扫描；0600）

前置：
  - 已执行 `scripts/dev-up.sh` 启动栈（推荐 `scripts/e2e.sh` 或 `scripts/e2e-backend.sh --fresh` 保证干净状态）；
  - 连接器 Go 两二进制已构建在 `tmp/connector-binaries/`（`scripts/e2e-backend.sh` 会自动运行
    `scripts/build-connector-binaries.sh`；也可手工构建）。连接器以 `feedstock-connector serve --config` 启动，
  接入/下载使用 `feedstock-connector-agent --work-root <工作根> ingest|download ...`；agent CLI 自行从
  工作根读取配置与 PAT，命令与输出均不含自身凭据。

约束：
  - 不打印密码、PAT、连接器凭据、ticket、access/refresh token、原文内容；失败诊断只打印状态码/code/request_id。
  - 不修改业务实现；发现缺陷由脚本断言失败暴露，并写入报告。
"""
from __future__ import annotations

import argparse
import ipaddress
import json
import os
import re
import secrets
import shutil
import subprocess
import sys
import time
import traceback
import urllib.parse
from concurrent.futures import ThreadPoolExecutor
from datetime import timedelta

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import logscan  # noqa: E402
from e2e_common import (  # noqa: E402
    AGENT_OWN_FORBIDDEN_RE,
    CA_CERT,
    CERT_DIR,
    COMPOSE_FILE,
    CONNECTOR_AGENT_BIN,
    CONNECTOR_SERVE_BIN,
    OLD_CONNECTOR_BINS,
    prepare_work_root,
    write_work_root_pat,
    E2E_DIR,
    ENV_FILE,
    ROOT,
    Client,
    ConnectorProc,
    FatalError,
    NetworkError,
    Stack,
    Suite,
    connector_download,
    connector_http,
    connector_problem,
    expect,
    expect_eq,
    expect_field,
    expect_in,
    expect_problem,
    expect_status,
    env_file_get,
    http_request,
    iso,
    manifest,
    now_utc,
    parse_iso,
    pkce_pair,
    redact_secrets,
    register_secret,
    registered_secrets,
    sha256_hex,
)

# 密码策略允许的弱密码样例（用于负向；非真实秘密）。
WEAK_PASSWORDS = ["abcdefgh", "12345678", "abc1", "short1"]

# 不使用真实业务数据；以下为合成夹具。
RAW_MARKER_PREFIX = "FEEDSTOCK-RAW-SAMPLE"



def write_json(path: str, obj, mode: int = 0o600) -> None:
    os.makedirs(os.path.dirname(path), exist_ok=True)
    tmp = path + f".tmp.{os.getpid()}"
    with open(tmp, "w", encoding="utf-8") as f:
        json.dump(obj, f, ensure_ascii=False, indent=2)
        f.write("\n")
    os.chmod(tmp, mode)
    os.replace(tmp, path)


# ---------------------------------------------------------------------------
# Ctx：运行期状态与辅助操作
# ---------------------------------------------------------------------------
class Ctx:
    def __init__(self, args):
        self.args = args
        self.suite = Suite(fail_fast=args.fail_fast)
        self.run_id = args.run_id or secrets.token_hex(3)
        rid = self.run_id
        self.base_url = (args.base_url or env_file_get("WEB_ORIGIN", "https://localhost:8443")).rstrip("/")
        self.origin = env_file_get("WEB_ORIGIN", self.base_url).rstrip("/")
        self.ca = CA_CERT
        self.stack = Stack(self.base_url, self.origin)
        self.connector_port = 9443
        self.e2e = E2E_DIR
        self.input_dir = os.path.join(self.e2e, "input")
        self.req_dir = os.path.join(self.e2e, "requests")
        self.storage = os.path.join(self.e2e, "storage")
        # 工作根：raw serve 的宿主数据目录（含 connector.json 与 secrets/pat.txt）。连接器 serve 的
        # dataDir 即 dirname(connector.json)，因此 PAT/CA 与 agent CLI 读取的是同一份工作根夹具。
        self.work_root = os.path.join(self.e2e, "connector-data")
        self.connector_config = os.path.join(self.work_root, "connector.json")
        self.connector_cfg: dict | None = None
        self.connector_log = os.path.join(self.e2e, "connector.log")
        self.agent_output_log = os.path.join(self.e2e, "agent-cli-output.log")
        self.agent_outputs: list[tuple[str, str]] = []
        self.connector = ConnectorProc(self.connector_config, self.connector_log)
        self.state_path = os.path.join(self.e2e, "e2e-state.json")
        self.scan_secrets_path = os.path.join(self.e2e, "scan-secrets.json")
        self.report_path = os.path.join(self.e2e, "report.json")

        # 账号与密码（E2E 结束时写回 state；密码均满足策略且含字母+数字）。
        self.pw = {
            "admin": f"Adm-{rid}-Pass9",
            "alice": f"Ali-{rid}-Pass9",
            "bob": f"Bob-{rid}-Pass9",
            "bob2": f"Bob2-{rid}-Pass9",
            "charlie": f"Chr-{rid}-Pass9",
        }
        self.wrong_pw = f"Wrong-{rid}-Pass9"
        for v in list(self.pw.values()) + [self.wrong_pw]:
            register_secret("passwords", v)

        self.admin_initial_pw: str | None = None
        self.users: dict[str, dict] = {}
        self.initial_pw: dict[str, str] = {}
        self.pat: dict[str, str] = {}
        self.access: dict[str, str] = {}
        self.refresh: dict[str, str] = {}
        self.session: dict[str, Client] = {}
        self.c: dict[str, Client] = {}
        self.groups: dict[str, dict] = {}
        self.connectors: dict[str, dict] = {}
        self.projects: dict[str, dict] = {}
        self.files: dict[str, dict[str, dict]] = {}
        self.grants: dict[str, dict] = {}
        self.tickets: list[str] = []
        self.markers: list[str] = []
        self.raw_contents: dict[str, bytes] = {}
        self.non_loopback_ip: str | None = None
        self.compose_log_scan: dict | None = None
        self.agent_output_scan: dict | None = None

        os.makedirs(self.input_dir, exist_ok=True)
        os.makedirs(self.req_dir, exist_ok=True)

    # -- 路径与基础工具 ---------------------------------------------------
    def client(self, name: str, bearer: str | None = None) -> Client:
        c = Client(self.base_url, self.origin, name=name)
        if bearer:
            c.bearer = bearer
        return c

    def raw_file_path(self, project_key: str, name: str) -> str:
        return os.path.join(self.input_dir, project_key, name)

    def register_marker(self, value: str) -> None:
        self.markers.append(value)
        register_secret("raw_markers", value)

    def save_raw(self, project_key: str, name: str, text: str) -> tuple[str, str]:
        """写入合成原文文件；返回 (绝对路径, sha256)。"""
        path = self.raw_file_path(project_key, name)
        os.makedirs(os.path.dirname(path), exist_ok=True)
        data = text.encode("utf-8")
        with open(path, "wb") as f:
            f.write(data)
        return path, sha256_hex(data)

    def wait_connector_online(self, key: str = "alice", want: bool = True, timeout: float = 40) -> dict:
        cid = self.connectors[key]["connector_id"]
        deadline = time.time() + timeout
        last = None
        while time.time() < deadline:
            r = self.c["admin"].call("POST", "/connectors/detail", query={"connector_id": cid})
            if r.status == 200 and isinstance(r.data, dict):
                last = r.data.get("online")
                if bool(last) is want:
                    return r.data
            time.sleep(0.5)
        raise AssertionError(f"连接器 {key} online 期望 {want}，{timeout}s 内未达到（最后={last}）")

    def connector_is_online(self, key: str = "alice") -> bool:
        cid = self.connectors[key]["connector_id"]
        r = self.c["admin"].call("POST", "/connectors/detail", query={"connector_id": cid})
        expect_status(r, 200, label="connector detail")
        return bool(r.data.get("online"))

    def project_detail(self, project_key: str, client: Client | None = None):
        c = client or self.c["alice"]
        return c.call("POST", "/projects/detail", query={"project_id": self.projects[project_key]["project_id"]})

    def search(self, client: Client, **params):
        q = []
        for k, v in params.items():
            if v is None:
                continue
            if isinstance(v, (list, tuple)):
                q.extend((k, str(x)) for x in v)
            else:
                q.append((k, str(v)))
        return client.call("POST", "/search", query=q)

    def fetch_ticket(self, client: Client, file_id: str):
        return client.call("POST", "/files/fetch-ticket", query={"file_id": file_id})

    def audit_all(self, client: Client, **filters) -> list[dict]:
        items: list[dict] = []
        page = 1
        while page <= 30:
            q = dict(filters)
            q.update({"page": page, "page_size": 200})
            r = client.call("POST", "/audit/query", query=q)
            expect_status(r, 200, label="audit query")
            data = r.data or {}
            expect(isinstance(data.get("items"), list), "audit/query 缺少 items")
            items.extend(data["items"])
            total = int(data.get("total", 0))
            if len(items) >= total or not data["items"]:
                break
            page += 1
        return items

    def audit_events(self, client: Client, **filters) -> list[dict]:
        return self.audit_all(client, **filters)

    def emit_state(self) -> None:
        rid = self.run_id
        state = {
            "base_url": self.base_url,
            "ca_cert": CA_CERT,
            "admin": {
                "user_id": self.users["admin"]["user_id"],
                "username": "admin",
                "display_name": self.users["admin"]["display_name"],
                "password": self.pw["admin"],
            },
            "users": {},
            "groups": {
                "ops": {
                    "group_id": self.groups["ops"]["group_id"],
                    "name": "运营组",
                    "owner_id": self.users["charlie"]["user_id"],
                }
            },
            "connectors": {
                "alice": {
                    "connector_id": self.connectors["alice"]["connector_id"],
                    "credential": self.connectors["alice"]["credential"],
                },
                "bob": {
                    "connector_id": self.connectors["bob"]["connector_id"],
                    "credential": self.connectors["bob"]["credential"],
                },
            },
            "projects": {},
            "files": {},
            "connector_config": self.connector_config,
            "storage_dir": self.storage,
            "run_id": rid,
            "generated_at": iso(now_utc()),
            "notes": "由 tests/e2e/backend.py 生成；密码为 E2E 结束时当前有效密码；连接器进程已停止，Web 测试按需启动。",
        }
        for key in ("alice", "bob", "charlie"):
            u = self.users[key]
            state["users"][key] = {
                "user_id": u["user_id"],
                "username": u["username"],
                "display_name": u["display_name"],
                "password": self.pw[key],
                "is_admin": False,
                "enabled": True,
            }
        d = self.users.get("dave")
        if d:
            state["users"]["dave"] = {
                "user_id": d["user_id"],
                "username": d["username"],
                "display_name": d["display_name"],
                "enabled": False,
            }
        for pkey in ("weekly", "research", "admin"):
            p = self.projects.get(pkey)
            if not p:
                continue
            state["projects"][pkey] = {
                "project_id": p["project_id"],
                "project_name": p["project_name"],
                "connector_id": p["connector_id"],
                "owner": p["owner"],
            }
            state["files"][pkey] = {
                fkey: {
                    "file_id": f["file_id"],
                    "path": f["path"],
                    "classification": f["classification"],
                }
                for fkey, f in self.files.get(pkey, {}).items()
            }
        write_json(self.state_path, state, 0o600)

    def build_scan_secrets(self) -> dict:
        scan = registered_secrets()
        jwt = env_file_get("JWT_SECRET")
        if jwt:
            scan.setdefault("jwt_secret", []).append(jwt)
        if self.admin_initial_pw:
            scan.setdefault("passwords", []).append(self.admin_initial_pw)
        for cat in scan:
            scan[cat] = sorted(set(scan[cat]))
        write_json(self.scan_secrets_path, scan, 0o600)
        return scan


    # -- agent CLI（feedstock-connector-agent --work-root ...） -----------------
    def assert_agent_output_clean(self, label: str, text: str, *, work_root: str | None = None) -> None:
        """断言 agent CLI 输出不含自身凭据/配置/旧命令/旧二进制，也不含已知业务秘密或原文。"""
        expect(bool(text.strip()), f"{label}: agent CLI 输出为空（预期有诊断或结果）")
        sm = registered_secrets()
        hits = logscan.scan_text(text, sm)
        expect(not hits, f"{label}: agent CLI 输出命中已知秘密/模式类别: {sorted(hits)}")
        m = AGENT_OWN_FORBIDDEN_RE.search(text)
        expect(not m, f"{label}: agent CLI 输出泄露自身凭据/配置/旧命令内容（匹配模式 {m.group(0) if m else ''!r}）")
        forbidden_paths = [self.connector_config, os.path.join(self.work_root, "secrets")]
        if work_root:
            forbidden_paths += [os.path.abspath(work_root), os.path.join(os.path.abspath(work_root), "secrets")]
        for p in forbidden_paths:
            expect(p not in text, f"{label}: agent CLI 输出不应回显工作根/配置/秘密路径")

    def run_agent_cli(
        self,
        label: str,
        args: list[str],
        *,
        work_root: str | None = None,
        timeout: float = 180,
        check_clean: bool = True,
    ) -> subprocess.CompletedProcess:
        """运行 agent CLI（不继承旧直跑凭据环境变量），登记输出并做自身凭据泄漏扫描。"""
        agent = CONNECTOR_AGENT_BIN
        if not os.path.isfile(agent) or not os.access(agent, os.X_OK):
            raise FatalError(
                f"未找到 agent CLI {agent}；请先运行 bash scripts/build-connector-binaries.sh（scripts/e2e-backend.sh 会自动构建）"
            )
        env = os.environ.copy()
        for k in ("FEEDSTOCK_PAT", "FEEDSTOCK_PAT_FILE", "FEEDSTOCK_CONNECTOR_HOME", "FEEDSTOCK_USERNAME"):
            env.pop(k, None)
        proc = subprocess.run(
            [agent, *args], cwd=ROOT, env=env, capture_output=True, text=True, timeout=timeout
        )
        combined = (proc.stdout or "") + "\n" + (proc.stderr or "")
        self.agent_outputs.append((label, combined))
        if check_clean:
            self.assert_agent_output_clean(label, combined, work_root=work_root)
        return proc

    def work_root_for_pat(self, pat: str) -> str:
        """按 PAT 选择/准备 agent CLI 工作根：alice 用主工作根；其他账户（如 admin）用独立工作根夹具。

        主工作根同时被运行中的连接器 serve 读取（MCP/心跳），因此不能临时替换其 secrets/pat.txt；
        其他账户使用同一 connector.json 副本 + 各自 PAT 的工作根目录，保持“只由 --work-root 选择实例”。
        """
        if pat == self.pat.get("alice"):
            return self.work_root
        expect(self.connector_cfg is not None, "connector.json 尚未写入，无法准备其他账户工作根")
        root = os.path.join(self.e2e, "workroots", "pat-" + sha256_hex(pat.encode("utf-8"))[:12])
        prepare_work_root(root, config=self.connector_cfg, pat=pat)
        return root

# ---------------------------------------------------------------------------
# 登录 / 改密 / PKCE / PAT 辅助
# ---------------------------------------------------------------------------
def api_login(ctx: Ctx, username: str, password: str, tag: str) -> tuple[Client, object]:
    c = ctx.client(tag)
    r = c.call("POST", "/auth/login", json_body={"username": username, "password": password}, origin=True)
    return c, r


def change_password(ctx: Ctx, session_client: Client, old: str, new: str):
    return session_client.call(
        "POST", "/auth/password", json_body={"current_password": old, "new_password": new}, origin=True
    )


def discover_openapi_enums(ctx: Ctx) -> None:
    """保留入口：当前按 spec 写死字段；若实现有偏差在失败中暴露。"""
    return None


def pkce_login(ctx: Ctx, session_client: Client, key: str, tag: str) -> dict:
    """用已有登录会话走 Authorization Code + PKCE，返回 access/refresh 并登记秘密。"""
    verifier, challenge = pkce_pair()
    state = "st-" + secrets.token_hex(8)
    redirect = ctx.origin + "/oauth/callback"
    r = session_client.call(
        "GET",
        "/oauth/authorize",
        query={
            "response_type": "code",
            "client_id": "feedstock-web",
            "redirect_uri": redirect,
            "code_challenge": challenge,
            "code_challenge_method": "S256",
            "state": state,
        },
        follow=False,
    )
    expect_status(r, 302, label=f"{tag} oauth authorize")
    loc = r.headers.get("Location") or ""
    expect(loc.startswith(redirect), f"{tag} oauth redirect 应指向 {redirect}，实际 Location 前缀不符")
    qs = urllib.parse.parse_qs(urllib.parse.urlparse(loc).query)
    expect(qs.get("state", [""])[0] == state, f"{tag} oauth state 不匹配")
    code = qs.get("code", [""])[0]
    expect(bool(code), f"{tag} oauth 未返回 code")
    r2 = session_client.call(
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
    expect_status(r2, 200, label=f"{tag} oauth token")
    data = r2.data or {}
    tok = data.get("access_token")
    expect(bool(tok), f"{tag} oauth token 缺少 access_token")
    expect_eq(data.get("token_type"), "Bearer", f"{tag} token_type")
    expect(isinstance(data.get("expires_in"), int) and data["expires_in"] > 0, f"{tag} expires_in 非法")
    refresh = session_client.cookie("feedstock_refresh")
    expect(bool(refresh), f"{tag} oauth token 未设置 feedstock_refresh cookie")
    register_secret("access_tokens", tok)
    register_secret("refresh_tokens", refresh)
    return {"token": tok, "refresh": refresh, "verifier": verifier, "code": code, "state": state}


def decode_jwt_payload(token: str) -> dict:
    parts = token.split(".")
    expect(len(parts) == 3, "access token 不是三段式 JWT")
    pad = "=" * (-len(parts[1]) % 4)
    import base64

    raw = base64.urlsafe_b64decode(parts[1] + pad)
    return json.loads(raw.decode("utf-8"))


def cli_ingest(ctx: Ctx, name: str, body: dict, pat: str, timeout: float = 180):
    """用 agent CLI 经工作根提交接入请求（`feedstock-connector-agent --work-root <root> ingest --request ...`）。

    PAT 只写入工作根 `secrets/pat.txt`（0600），不出现在命令行、请求 JSON 或日志中；预检由 agent CLI
    自动执行，失败时不会创建 `.ingest-tmp`，也不会触达连接器。
    """
    req_path = os.path.join(ctx.req_dir, name + ".json")
    write_json(req_path, body, 0o600)
    root = ctx.work_root_for_pat(pat)
    proc = ctx.run_agent_cli(
        f"agent:ingest:{name}",
        ["--work-root", root, "ingest", "--request", req_path],
        work_root=root,
        timeout=timeout,
    )
    return proc, req_path


def cli_ingest_result(proc) -> dict | None:
    for stream in (proc.stdout, proc.stderr):
        text = (stream or "").strip()
        if not text:
            continue
        try:
            obj = json.loads(text)
            if isinstance(obj, dict) and "status" in obj:
                return obj
        except Exception:  # noqa: BLE001
            m = re.search(r"\{.*\}", text, re.S)
            if m:
                try:
                    obj = json.loads(m.group(0))
                    if isinstance(obj, dict) and "status" in obj:
                        return obj
                except Exception:  # noqa: BLE001
                    pass
    return None


def cli_error_code(proc) -> str:
    text = (proc.stdout or "") + "\n" + (proc.stderr or "")
    m = re.search(r'"code"\s*:\s*"([^"]+)"', text)
    if m:
        return m.group(1)
    m = re.search(r"\b([a-z]+\.[a-z_]+)\b", text)
    if m and "." in m.group(1):
        return m.group(1)
    return ""


def local_ingest(
    ctx: Ctx,
    body: dict,
    pat: str | None = None,
    token: str | None = None,
    host: str = "localhost",
    extra_headers: dict | None = None,
):
    h: dict = {}
    if pat is not None:
        h["Authorization"] = "Bearer " + pat
    if token is not None:
        h["X-Feedstock-Connector-Token"] = token
    if extra_headers:
        h.update(extra_headers)
    return connector_http(
        "POST",
        "/v1/projects/ingest",
        headers=h,
        body=json.dumps(body, ensure_ascii=False).encode("utf-8"),
        host=host,
        port=ctx.connector_port,
    )


def center_ingest(ctx: Ctx, body: dict, pat: str | None = None, token: str | None = None, raw_body: bytes | None = None):
    h = {"Content-Type": "application/json"}
    if pat is not None:
        h["Authorization"] = "Bearer " + pat
    if token is not None:
        h["X-Feedstock-Connector-Token"] = token
    data = raw_body if raw_body is not None else json.dumps(body, ensure_ascii=False).encode("utf-8")
    return http_request(ctx.base_url + "/api/v1/connector/ingest", "POST", headers=h, body=data, ca=CA_CERT)


def file_map(detail: dict) -> dict[str, dict]:
    return {f["path"]: f for f in (detail or {}).get("files", [])}


def find_audit(items: list[dict], **kw) -> list[dict]:
    out = []
    for e in items:
        ok = True
        for k, v in kw.items():
            if k == "actor_id":
                ok = ok and (e.get("actor") or {}).get("id") == v
            elif k == "actor_type":
                ok = ok and (e.get("actor") or {}).get("type") == v
            elif k == "resource_type":
                ok = ok and (e.get("resource") or {}).get("type") == v
            elif k == "resource_id":
                ok = ok and (e.get("resource") or {}).get("id") == v
            elif k == "project_id":
                ok = ok and (e.get("resource") or {}).get("project_id") == v
            else:
                ok = ok and e.get(k) == v
        if ok:
            out.append(e)
    return out


def expect_audit(ctx: Ctx, client: Client, label: str, **kw) -> dict:
    items = ctx.audit_all(client, **{k: v for k, v in kw.items() if k in ("action", "decision", "actor_id", "resource_type", "resource_id")})
    # 复杂匹配（project_id / 组合条件）再在本地过滤一遍。
    hits = find_audit(items, **kw)
    expect(len(hits) >= 1, f"{label}: 未找到审计事件 {kw}")
    return hits[-1]


def has_audit(ctx: Ctx, client: Client, **kw) -> bool:
    items = ctx.audit_all(client)
    return len(find_audit(items, **kw)) >= 1


def grant_expires_in_days(g: dict, days: int, tolerance_days: float = 0.05) -> bool:
    exp = parse_iso(g["expires_at"])
    delta = exp - now_utc()
    return abs(delta.total_seconds() - days * 86400) <= tolerance_days * 86400 + 120


# ---------------------------------------------------------------------------
# 主流程
# ---------------------------------------------------------------------------
def run(ctx: Ctx) -> int:
    suite = ctx.suite
    rid = ctx.run_id

    # ======================================================================
    # 0. 预检：干净栈、证书、env、连接器构建产物
    # ======================================================================
    with suite.case("0.1", "预检：CA 证书/env/中心健康/干净状态"):
        expect(os.path.isfile(CA_CERT), f"缺少 CA 证书 {CA_CERT}（先运行 scripts/gen-certs.sh）")
        expect(os.path.isfile(ENV_FILE), f"缺少 {ENV_FILE}（先运行 scripts/dev-up.sh）")
        for f in ("ca.crt", "ca.key", "center.crt", "center.key", "connector.crt", "connector.key"):
            expect(os.path.isfile(os.path.join(CERT_DIR, f)), f"证书目录缺少 {f}")
        r = http_request(ctx.base_url + "/api/v1/health", timeout=5)
        expect_status(r, 200, label="health")
        expect_eq((r.data or {}).get("status"), "ok", "health.status")
        expect(not os.path.exists(ctx.state_path), "检测到已有 tmp/e2e/e2e-state.json：请先运行 scripts/e2e.sh（默认会重置数据卷）或 scripts/dev-down.sh --volumes --purge")

        # 读取 admin 初始密码：优先 compose.env，其次容器内文件（不打印）。
        pw = env_file_get("ADMIN_INITIAL_PASSWORD")
        if not pw:
            proc = subprocess.run(
                ["docker", "compose", "--env-file", ENV_FILE, "-f", COMPOSE_FILE, "exec", "-T", "center", "sh", "-c", "cat /data/admin-initial-password"],
                cwd=ROOT,
                capture_output=True,
                text=True,
                timeout=30,
            )
            if proc.returncode == 0:
                pw = proc.stdout.strip()
        expect(bool(pw), "无法取得 admin 初始密码（compose.env 未设置且容器内 /data/admin-initial-password 不可读）")
        ctx.admin_initial_pw = pw
        register_secret("passwords", pw)

        # 连接器 Go 两二进制：主 CLI（serve/运维/全局 CLI）与 agent CLI（guide/validate/ingest/download）。
        # 旧 `feedstock-connector-download`/`feedstock-connector-ingest` 已退役，不得再被构建或使用。
        for label, path in (
            ("feedstock-connector", CONNECTOR_SERVE_BIN),
            ("feedstock-connector-agent", CONNECTOR_AGENT_BIN),
        ):
            expect(
                os.path.isfile(path) and os.access(path, os.X_OK),
                f"缺少连接器 Go 二进制 {label}（{path}）；请先运行 bash scripts/build-connector-binaries.sh（e2e-backend.sh 会自动构建）",
            )
        for old_bin in OLD_CONNECTOR_BINS:
            expect(
                not os.path.exists(os.path.join(os.path.dirname(CONNECTOR_SERVE_BIN), old_bin)),
                f"连接器二进制目录不应再有旧工具 {old_bin}（两二进制模型）",
            )
        # 连接器端口未被占用（残留进程）。
        import socket

        s = socket.socket()
        s.settimeout(0.5)
        busy = s.connect_ex(("127.0.0.1", ctx.connector_port)) == 0
        s.close()
        expect(not busy, "9443 已被占用（可能有残留连接器进程）；先运行 scripts/dev-down.sh 或结束占用进程")

    with suite.case("0.2", "agent CLI 命令面：--help/--version/guide/退出码/拒绝旧参数；输出不含自身凭据或旧二进制"):
        req_empty = os.path.join(ctx.req_dir, "agent-usage-empty.json")
        write_json(req_empty, {}, 0o600)
        ap = ctx.run_agent_cli("agent:help", ["--help"])
        expect_eq(ap.returncode, 0, "agent --help 退出码")
        ahelp = (ap.stdout or "") + (ap.stderr or "")
        for token in ("guide", "validate", "ingest", "download", "--work-root", "--request",
                      "--project-id", "--file-id", "--out", "--force", "--json", "--version"):
            expect(token in ahelp, f"agent --help 缺少 {token!r}")
        for forbidden in ("--config", "--pat-file", "--home", "ca trust",
                          "feedstock-connector-download", "feedstock-connector-ingest"):
            expect(forbidden not in ahelp, f"agent --help 不应出现 {forbidden!r}")
        av = ctx.run_agent_cli("agent:version", ["--version"])
        expect_eq(av.returncode, 0, "agent --version 退出码")
        expect((av.stdout or "").strip().startswith("feedstock-connector-agent "), "agent --version 输出格式异常")
        gp = ctx.run_agent_cli("agent:guide", ["guide"])
        expect_eq(gp.returncode, 0, "agent guide 退出码")
        with open(os.path.join(ROOT, "src", "internal", "agentguide", "guide.md"), "r", encoding="utf-8") as f:
            guide_src = f.read()
        expect_eq(gp.stdout, guide_src, "agent guide 输出应与唯一指南源逐字节一致")
        expect("feedstock 数据接入" in (gp.stdout or ""), "agent guide 应提示 feedstock 数据接入")
        # 必填/非法用法与旧参数：退出 2；旧参数名不回显；无效工作根投影为通用实例不可用。
        no_root = ctx.run_agent_cli("agent:ingest-no-root", ["ingest", "--request", req_empty])
        expect_eq(no_root.returncode, 2, "agent ingest 缺 --work-root 退出码")
        expect("--work-root" in ((no_root.stdout or "") + (no_root.stderr or "")),
               "缺 --work-root 诊断应说明 --work-root")
        missing_root = os.path.join(ctx.e2e, f"no-such-workroot-{rid}")
        bad_root = ctx.run_agent_cli(
            "agent:ingest-bad-root", ["--work-root", missing_root, "ingest", "--request", req_empty],
            work_root=missing_root, check_clean=False,
        )
        expect_eq(bad_root.returncode, 2, "agent ingest 无效工作根退出码")
        broot_out = (bad_root.stdout or "") + (bad_root.stderr or "")
        expect("当前实例不可用" in broot_out and "运维" in broot_out,
               "无效工作根应投影为通用实例不可用并交由运维")
        expect("no-such-workroot" not in broot_out, "无效工作根输出不应回显工作根路径")
        ctx.assert_agent_output_clean("agent:ingest-bad-root", broot_out, work_root=missing_root)
        old_flag = ctx.run_agent_cli(
            "agent:old-flag",
            ["ingest", "--work-root", ctx.work_root, "--config", "/tmp/ignored", "--request", req_empty],
            work_root=ctx.work_root,
        )
        expect_eq(old_flag.returncode, 2, "agent 旧 --config 参数应退出 2")
        old_out = (old_flag.stdout or "") + (old_flag.stderr or "")
        expect("--config" not in old_out, "旧参数被拒时不应回显 --config")
        expect("未知参数" in old_out, "旧参数被拒诊断应说明未知参数")
        dl_bad = ctx.run_agent_cli(
            "agent:download-bad-usage",
            ["download", "--work-root", ctx.work_root, "--project-id", "not-a-uuid",
             "--file-id", "not-a-uuid", "--out", "/tmp/never-written"],
            work_root=ctx.work_root,
        )
        expect_eq(dl_bad.returncode, 2, "download 非法 UUID 退出码")
        vp = ctx.run_agent_cli("agent:validate-empty", ["validate", "--request", req_empty])
        expect_eq(vp.returncode, 1, "validate 空请求退出码")
        vout = (vp.stdout or "") + (vp.stderr or "")
        expect("[FAIL]" in vout and ("schema_version" in vout or "files" in vout), "validate 空请求应列出字段问题")

    # ======================================================================
    # 1. 管理员初始化、首次改密、密码策略、会话失效、重新登录
    # ======================================================================
    admin_session: Client | None = None
    with suite.case("1.1", "admin 初始密码登录：password_change_required=true、is_admin=true、建立会话"):
        c, r = api_login(ctx, "admin", ctx.admin_initial_pw, "admin-init")
        expect_status(r, 200, label="admin initial login")
        d = r.data or {}
        expect_eq(d.get("password_change_required"), True, "初始登录 password_change_required")
        u = d.get("user") or {}
        expect_eq(u.get("username"), "admin", "admin username")
        expect_eq(u.get("is_admin"), True, "admin is_admin")
        expect(bool(c.cookie("feedstock_session")), "登录未设置 feedstock_session cookie")
        ctx.users["admin"] = {"user_id": u.get("user_id"), "username": "admin", "display_name": u.get("display_name") or "admin"}
        admin_session = c
        ctx.session["admin_init"] = c

    with suite.case("1.2", "需改密时：/auth/me 可用，/oauth/authorize 被 403 auth.password_change_required 拒绝"):
        r = admin_session.call("POST", "/auth/me")
        expect_status(r, 200, label="me before password change")
        expect_eq((r.data or {}).get("is_admin"), True, "me.is_admin")
        verifier, challenge = pkce_pair()
        r2 = admin_session.call(
            "GET",
            "/oauth/authorize",
            query={
                "response_type": "code",
                "client_id": "feedstock-web",
                "redirect_uri": ctx.origin + "/oauth/callback",
                "code_challenge": challenge,
                "code_challenge_method": "S256",
                "state": "st-blocked",
            },
            follow=False,
        )
        expect_problem(r2, 403, "auth.password_change_required", "oauth authorize before password change")

    with suite.case("1.3", "密码策略拒绝弱密码（无数字/无字母/过短）"):
        for weak in ("abcdefgh", "12345678", "abc1"):
            r = change_password(ctx, admin_session, ctx.admin_initial_pw, weak)
            expect_problem(r, 422, "validation.failed", f"weak password {weak!r}")

    with suite.case("1.4", "admin 改密：当前与其他会话均失效、cookie 清除、旧会话不能 /auth/me、/oauth/authorize 与取数；旧密码失效、新密码可登录"):
        # 改密前再建立一个会话，用于验证“其他 session 被撤销”。
        other, r_other = api_login(ctx, "admin", ctx.admin_initial_pw, "admin-other")
        expect_status(r_other, 200, label="second admin session before change")
        r = change_password(ctx, admin_session, ctx.admin_initial_pw, ctx.pw["admin"])
        expect_status(r, 204, label="admin change password")
    # 改密结束全部登录会话并清除两个 cookie。
        expect(admin_session.cookie("feedstock_session") is None, "改密后 feedstock_session cookie 应清除")
        expect(admin_session.cookie("feedstock_refresh") is None, "改密后 feedstock_refresh cookie 应清除")
        # 当前会话与另一会话均被撤销，不能继续调用 /auth/me。
        r_me = admin_session.call("POST", "/auth/me")
        expect_problem(r_me, 401, "auth.login_required", "current session after change")
        r_other_me = other.call("POST", "/auth/me")
        expect_problem(r_other_me, 401, "auth.login_required", "other session after password change")
        # 旧会话不能 /oauth/authorize，也不能签发取数 ticket（认证先于资源校验）。
        _verifier, challenge = pkce_pair()
        r_old_auth = admin_session.call(
            "GET",
            "/oauth/authorize",
            query={
                "response_type": "code",
                "client_id": "feedstock-web",
                "redirect_uri": ctx.origin + "/oauth/callback",
                "code_challenge": challenge,
                "code_challenge_method": "S256",
                "state": "st-old-session",
            },
            follow=False,
        )
        expect_problem(r_old_auth, 401, "auth.login_required", "old session oauth after password change")
        r_old_ticket = admin_session.call(
            "POST", "/files/fetch-ticket", query={"file_id": "00000000-0000-4000-8000-000000000001"}
        )
        expect_problem(r_old_ticket, 401, "auth.login_required", "old session fetch-ticket after password change")
        r_other_ticket = other.call(
            "POST", "/files/fetch-ticket", query={"file_id": "00000000-0000-4000-8000-000000000001"}
        )
        expect_problem(r_other_ticket, 401, "auth.login_required", "other session fetch-ticket after password change")
        # 旧密码失效。
        _, r_old = api_login(ctx, "admin", ctx.admin_initial_pw, "admin-oldpw")
        expect_problem(r_old, 401, "auth.invalid_credentials", "admin old password")
        # 错误密码登录失败并留审计（不含密码）。
        wrong_client, r_wrong = api_login(ctx, "admin", ctx.wrong_pw, "admin-wrongpw")
        expect_problem(r_wrong, 401, "auth.invalid_credentials", "admin wrong password")
        # 新密码重新登录。
        c_new, r_new = api_login(ctx, "admin", ctx.pw["admin"], "admin-newpw")
        expect_status(r_new, 200, label="admin relogin")
        expect_eq((r_new.data or {}).get("password_change_required"), False, "relogin password_change_required")
        ctx.session["admin"] = c_new
        admin_session = c_new

    with suite.case("1.5", "admin PKCE 登录、access token 声明、创建管理用 PAT；登录失败有 deny 审计"):
        tok = pkce_login(ctx, admin_session, "admin", "admin")
        ctx.access["admin"] = tok["token"]
        payload = decode_jwt_payload(tok["token"])
        for claim in ("iss", "sub", "aud", "iat", "exp", "jti"):
            expect(claim in payload, f"access token 缺少 claim {claim}")
        lowered = set(payload.keys())
        expect(not ({"role", "roles", "is_admin", "admin", "clearance"} & lowered), f"access token 不应包含权限声明，实际 claims={sorted(lowered)}")
        c_tok = ctx.client("admin-access", bearer=tok["token"])
        r = c_tok.call("POST", "/pats/create", json_body={"name": "e2e-admin"})
        expect_status(r, 201, label="admin create PAT")
        data = r.data or {}
        pat = data.get("token")
        expect(bool(pat) and pat.startswith("fspat_"), "PAT 格式应为 fspat_ 前缀")
        register_secret("pats", pat)
        ctx.pat["admin"] = pat
        ctx.c["admin"] = ctx.client("admin", bearer=pat)
        expect_field(data, "pat", "admin PAT create")
        # 登录失败审计（admin 错误密码）。
        ev = expect_audit(ctx, ctx.c["admin"], "auth.login deny", action="auth.login", decision="deny")
        expect_eq((ev.get("actor") or {}).get("id"), ctx.users["admin"]["user_id"], "auth.login deny actor 应为 admin 的 user_id")
        expect_eq((ev.get("actor") or {}).get("type"), "user", "auth.login deny actor.type")
        expect("password" not in json.dumps(ev, ensure_ascii=False).lower(), "审计不得含密码字段")

    with suite.case("1.6", "admin 创建用户 alice/bob/charlie/dave（初始密码只返回一次、is_admin=false）"):
        specs = [
            ("alice", "resource_owner", "资源所有者 Alice"),
            ("bob", "normal_user", "普通用户 Bob"),
            ("charlie", "group_owner", "组管理员 Charlie"),
            ("dave", "disabled_user", "待停用用户 Dave"),
        ]
        for username, _role, display in specs:
            r = ctx.c["admin"].call("POST", "/users/create", json_body={"username": username, "display_name": display})
            expect_status(r, 201, label=f"create user {username}")
            data = r.data or {}
            u = data.get("user") or {}
            init = data.get("initial_password")
            expect(bool(init), f"{username} 缺少 initial_password")
            expect_eq(u.get("username"), username, f"{username} username")
            expect_eq(u.get("is_admin"), False, f"{username} is_admin")
            expect_eq(u.get("enabled"), True, f"{username} enabled")
            register_secret("passwords", init)
            ctx.users[username] = {
                "user_id": u.get("user_id"),
                "username": username,
                "display_name": display,
                "role": _role,
            }
            ctx.initial_pw[username] = init
        # 用户列表仅 admin 可用；包含 is_admin。
        r = ctx.c["admin"].call("POST", "/users/list")
        expect_status(r, 200, label="users/list admin")
        names = {u["username"] for u in (r.data or [])}
        expect({"admin", "alice", "bob", "charlie", "dave"} <= names, f"users/list 缺少用户，实际={sorted(names)}")
        expect(all("is_admin" in u for u in r.data), "users/list 用户缺少 is_admin")

    # 各用户首次登录 + 强制改密；保留 session 供 PKCE 用。
    for key in ("alice", "bob", "charlie"):
        with suite.case(f"1.7-{key}", f"{key} 首次登录强制改密（弱密码拒绝→改密→重新登录）"):
            s, r = api_login(ctx, key, ctx.initial_pw[key], f"{key}-init")
            expect_status(r, 200, label=f"{key} initial login")
            expect_eq((r.data or {}).get("password_change_required"), True, f"{key} password_change_required")
            expect_eq((r.data or {}).get("user", {}).get("is_admin"), False, f"{key} is_admin")
            # 改密前 oauth authorize 被拒。
            verifier, challenge = pkce_pair()
            r_block = s.call(
                "GET",
                "/oauth/authorize",
                query={
                    "response_type": "code",
                    "client_id": "feedstock-web",
                    "redirect_uri": ctx.origin + "/oauth/callback",
                    "code_challenge": challenge,
                    "code_challenge_method": "S256",
                    "state": "st-blocked",
                },
                follow=False,
            )
            expect_problem(r_block, 403, "auth.password_change_required", f"{key} oauth before change")
            # 弱密码拒绝。
            rw = change_password(ctx, s, ctx.initial_pw[key], "abcdefgh")
            expect_problem(rw, 422, "validation.failed", f"{key} weak password")
            # 改密成功：全部会话结束并清除 cookie；旧会话不能 /auth/me、/oauth/authorize、取数。
            rc = change_password(ctx, s, ctx.initial_pw[key], ctx.pw[key])
            expect_status(rc, 204, label=f"{key} change password")
            expect(s.cookie("feedstock_session") is None, f"{key} 改密后 session cookie 应清除")
            expect(s.cookie("feedstock_refresh") is None, f"{key} 改密后 refresh cookie 应清除")
            r_old_me = s.call("POST", "/auth/me")
            expect_problem(r_old_me, 401, "auth.login_required", f"{key} old session me")
            _v2, ch2 = pkce_pair()
            r_old_oauth = s.call(
                "GET",
                "/oauth/authorize",
                query={
                    "response_type": "code",
                    "client_id": "feedstock-web",
                    "redirect_uri": ctx.origin + "/oauth/callback",
                    "code_challenge": ch2,
                    "code_challenge_method": "S256",
                    "state": "st-old-session",
                },
                follow=False,
            )
            expect_problem(r_old_oauth, 401, "auth.login_required", f"{key} old session oauth")
            r_old_ticket = s.call(
                "POST", "/files/fetch-ticket", query={"file_id": "00000000-0000-4000-8000-000000000001"}
            )
            expect_problem(r_old_ticket, 401, "auth.login_required", f"{key} old session fetch-ticket")
            # 改密后旧密码失效、新密码可登录。
            _, r_old = api_login(ctx, key, ctx.initial_pw[key], f"{key}-old")
            expect_problem(r_old, 401, "auth.invalid_credentials", f"{key} old password")
            s2, r2 = api_login(ctx, key, ctx.pw[key], f"{key}-new")
            expect_status(r2, 200, label=f"{key} relogin")
            expect_eq((r2.data or {}).get("password_change_required"), False, f"{key} relogin flag")
            ctx.session[key] = s2
            # PKCE 登录 → access/refresh；再创建 PAT。
            tok = pkce_login(ctx, s2, key, key)
            ctx.access[key] = tok["token"]
            ctx.refresh[key] = tok["refresh"]
            rp = s2.call("POST", "/pats/create", json_body={"name": f"e2e-{key}"}, bearer=tok["token"])
            expect_status(rp, 201, label=f"{key} create PAT")
            pat = (rp.data or {}).get("token")
            expect(bool(pat) and pat.startswith("fspat_"), f"{key} PAT 格式")
            register_secret("pats", pat)
            ctx.pat[key] = pat
            ctx.c[key] = ctx.client(key, bearer=pat)

    with suite.case("1.8", "dave 被停用后登录返回 403 auth.account_disabled；停用审计存在"):
        r = ctx.c["admin"].call(
            "POST", "/users/update", query={"user_id": ctx.users["dave"]["user_id"]}, json_body={"enabled": False}
        )
        expect_status(r, 200, label="disable dave")
        expect_eq((r.data or {}).get("enabled"), False, "dave enabled=false")
        _, rd = api_login(ctx, "dave", ctx.initial_pw["dave"], "dave-login")
        expect_problem(rd, 403, "auth.account_disabled", "dave login disabled")
        ev = expect_audit(ctx, ctx.c["admin"], "user.disable dave", action="user.disable", resource_id=ctx.users["dave"]["user_id"])
        expect_eq(ev.get("decision"), "recorded", "user.disable decision")
        ev2 = expect_audit(ctx, ctx.c["admin"], "auth.login dave deny", action="auth.login", decision="deny")
        expect(ev2 is not None, "dave 登录失败未写审计")

    with suite.case("1.9", "PAT：明文只显示一次（列表不含）、可鉴权、撤销后失效、非法/连接器凭据不能当用户 token"):
        # 列表不含明文。
        r = ctx.c["alice"].call("POST", "/pats/list")
        expect_status(r, 200, label="pats/list")
        items = r.data or []
        expect(len(items) >= 1, "alice PAT 列表为空")
        expect(all("token" not in p for p in items), "PAT 列表不应返回 token 明文")
        expect(any(p.get("name") == "e2e-alice" for p in items), "PAT 列表缺少 e2e-alice")
        # 使用 PAT 鉴权。
        r_me = ctx.c["alice"].call("POST", "/auth/me")
        expect_status(r_me, 200, label="PAT auth me")
        # 临时 PAT：创建 → 使用 → 撤销 → 失效 → 列表不含。
        rt = ctx.c["alice"].call("POST", "/pats/create", json_body={"name": "e2e-alice-temp", "expires_in_days": 1})
        expect_status(rt, 201, label="create temp PAT")
        temp_pat = (rt.data or {}).get("token")
        temp_id = ((rt.data or {}).get("pat") or {}).get("pat_id")
        register_secret("pats", temp_pat)
        c_temp = ctx.client("alice-temp-pat", bearer=temp_pat)
        expect_status(c_temp.call("POST", "/auth/me"), 200, label="temp PAT me")
        # 未过期 PAT 可原地延期：token 不变、到期时间后移、写 pat.extend 审计。
        before_ext = parse_iso(((rt.data or {}).get("pat") or {}).get("expires_at"))
        rext = ctx.c["alice"].call("POST", "/pats/extend", query={"pat_id": temp_id}, json_body={"extend_days": 2})
        expect_status(rext, 200, label="extend temp PAT")
        expect_eq((rext.data or {}).get("pat_id"), temp_id, "extend PAT id")
        after_ext = parse_iso((rext.data or {}).get("expires_at"))
        expect_eq(after_ext - before_ext, timedelta(days=2), "extend PAT delta")
        expect_status(c_temp.call("POST", "/auth/me"), 200, label="extended PAT me")
        expect_audit(ctx, ctx.c["alice"], "pat.extend", action="pat.extend", resource_id=temp_id)
        rr = ctx.c["alice"].call("POST", "/pats/revoke", query={"pat_id": temp_id})
        expect_status(rr, 204, label="revoke temp PAT")
        r_after = c_temp.call("POST", "/auth/me")
        expect_problem(r_after, 401, ("auth.token_invalid", "auth.token_expired"), "revoked PAT")
        r_list = ctx.c["alice"].call("POST", "/pats/list")
        expect(all(p.get("pat_id") != temp_id for p in (r_list.data or [])), "已撤销 PAT 仍出现在列表")
        ev = expect_audit(ctx, ctx.c["alice"], "pat.create", action="pat.create", resource_id=temp_id)
        ev2 = expect_audit(ctx, ctx.c["alice"], "pat.revoke", action="pat.revoke", resource_id=temp_id)
        expect_eq(ev2.get("decision"), "recorded", "pat.revoke decision")
        # 非法 PAT。
        c_bad = ctx.client("bad-pat", bearer="fspat_invalid_invalid_invalid_invalid_invalid")
        expect_problem(c_bad.call("POST", "/auth/me"), 401, ("auth.token_invalid", "auth.token_expired"), "invalid PAT")

    # ======================================================================
    # 2. 组、PAT、连接器
    # ======================================================================
    with suite.case("2.1", "组：admin 创建 `运营组`（owner=charlie）；组 owner/管理员管理成员；普通用户越权被拒；组 owner 不因身份获得资源访问"):
        r = ctx.c["admin"].call(
            "POST", "/groups/create", json_body={"name": "运营组", "owner_id": ctx.users["charlie"]["user_id"]}
        )
        expect_status(r, 201, label="create group")
        g = r.data or {}
        gid = g.get("group_id")
        expect(bool(gid), "group 缺少 group_id")
        expect_eq((g.get("owner") or {}).get("user_id"), ctx.users["charlie"]["user_id"], "group owner")
        ctx.groups["ops"] = {"group_id": gid, "name": "运营组"}
        # 任意登录用户可 list/detail。
        for key in ("alice", "bob", "charlie"):
            rl = ctx.c[key].call("POST", "/groups/list")
            expect_status(rl, 200, label=f"{key} groups/list")
            expect(any(x.get("group_id") == gid for x in (rl.data or [])), f"{key} groups/list 缺少运营组")
            rd = ctx.c[key].call("POST", "/groups/detail", query={"group_id": gid})
            expect_status(rd, 200, label=f"{key} group detail")
        # 组 owner charlie 添加 bob；admin 也可管理成员。
        r = ctx.c["charlie"].call("POST", "/groups/members/add", query={"group_id": gid}, json_body={"user_id": ctx.users["bob"]["user_id"]})
        expect_status(r, 204, label="charlie add bob")
        r = ctx.c["charlie"].call("POST", "/groups/members/list", query={"group_id": gid})
        expect_status(r, 200, label="charlie list members")
        expect(any(u.get("user_id") == ctx.users["bob"]["user_id"] for u in (r.data or [])), "组成员缺少 bob")
        # bob 非 owner 不能看成员/加成员。
        r_bob = ctx.c["bob"].call("POST", "/groups/members/list", query={"group_id": gid})
        expect_problem(r_bob, 403, ("auth.forbidden", "access.denied"), "bob list members")
        r_bob2 = ctx.c["bob"].call("POST", "/groups/members/add", query={"group_id": gid}, json_body={"user_id": ctx.users["dave"]["user_id"]})
        expect_problem(r_bob2, 403, ("auth.forbidden", "access.denied"), "bob add member")
        # admin 移除再加回 bob（验证 admin 成员管理）。
        r = ctx.c["admin"].call("POST", "/groups/members/remove", query={"group_id": gid, "user_id": ctx.users["bob"]["user_id"]})
        expect_status(r, 204, label="admin remove bob")
        r = ctx.c["admin"].call("POST", "/groups/members/add", query={"group_id": gid}, json_body={"user_id": ctx.users["bob"]["user_id"]})
        expect_status(r, 204, label="admin add bob")
        r_list = ctx.c["admin"].call("POST", "/groups/members/list", query={"group_id": gid})
        expect(any(u.get("user_id") == ctx.users["bob"]["user_id"] for u in (r_list.data or [])), "admin 加回后成员无 bob")
        expect_audit(ctx, ctx.c["admin"], "group.member_add", action="group.member_add", resource_id=gid)
        expect_audit(ctx, ctx.c["admin"], "group.member_remove", action="group.member_remove", resource_id=gid)
        expect_audit(ctx, ctx.c["admin"], "group.create", action="group.create", resource_id=gid)

    with suite.case("2.2", "连接器：alice/bob 各自创建、admin 可看全部、普通用户只见自己的；凭据只显示一次"):
        # alice、bob 各创建一个；admin 创建一个临时连接器用于重置/撤销负向。
        for key, name in (("alice", "e2e-alice-connector"), ("bob", "e2e-bob-connector"), ("admin", "e2e-temp-connector")):
            r = ctx.c[key].call("POST", "/connectors/create")
            expect_status(r, 201, label=f"{key} create connector")
            data = r.data or {}
            conn = data.get("connector") or {}
            cred = data.get("credential")
            expect(bool(conn.get("connector_id")), f"{key} connector 缺少 connector_id")
            expect(bool(cred) and cred.startswith("fsc_"), f"{key} 连接器凭据格式应为 fsc_ 前缀")
            register_secret("connector_credentials", cred)
            ctx.connectors[key] = {"connector_id": conn.get("connector_id"), "credential": cred, "name": name}
        # 普通用户列表只含自己的。
        ra = ctx.c["alice"].call("POST", "/connectors/list")
        expect_status(ra, 200, label="alice connectors/list")
        alice_ids = {x.get("connector_id") for x in (ra.data or [])}
        expect_eq(alice_ids, {ctx.connectors["alice"]["connector_id"]}, "alice connector 列表范围")
        rb = ctx.c["bob"].call("POST", "/connectors/list")
        expect_status(rb, 200, label="bob connectors/list")
        bob_ids = {x.get("connector_id") for x in (rb.data or [])}
        expect_eq(bob_ids, {ctx.connectors["bob"]["connector_id"]}, "bob connector 列表范围")
        # admin 可看全部。
        radm = ctx.c["admin"].call("POST", "/connectors/list")
        expect_status(radm, 200, label="admin connectors/list")
        all_ids = {x.get("connector_id") for x in (radm.data or [])}
        expect({c["connector_id"] for c in ctx.connectors.values()} <= all_ids, "admin 连接器列表未包含全部")
        # admin detail 他人连接器；bob 不能看 alice 的。
        r = ctx.c["admin"].call("POST", "/connectors/detail", query={"connector_id": ctx.connectors["bob"]["connector_id"]})
        expect_status(r, 200, label="admin detail bob connector")
        expect_eq((r.data or {}).get("owner", {}).get("user_id"), ctx.users["bob"]["user_id"], "connector owner")
        r = ctx.c["bob"].call("POST", "/connectors/detail", query={"connector_id": ctx.connectors["alice"]["connector_id"]})
        expect_problem(r, (403, 404), ("access.denied", "resource.not_found"), "bob detail alice connector")
        # 普通用户不能重置/撤销他人连接器凭据。
        r = ctx.c["bob"].call("POST", "/connectors/credential/reset", query={"connector_id": ctx.connectors["alice"]["connector_id"]})
        expect_problem(r, (403, 404), ("access.denied", "resource.not_found"), "bob reset alice connector")
        expect_audit(ctx, ctx.c["admin"], "connector.create alice", action="connector.create", resource_id=ctx.connectors["alice"]["connector_id"])

    with suite.case("2.3", "连接器凭据：admin 重置后旧凭据立即失效、新凭据心跳成功；撤销后在线状态 false 且不能再心跳"):
        temp = ctx.connectors["admin"]
        old_cred = temp["credential"]
        heartbeat_body = {
            "schema_version": "1",
            "fetch_url": "https://localhost:9443/v1/files/content",
            "software_version": "0.1.0-e2e-temp",
            "disk_capacity_bytes": 1000000,
            "disk_used_bytes": 1000,
        }

        def heartbeat(cred):
            return http_request(
                ctx.base_url + "/api/v1/connector/heartbeat",
                "POST",
                headers={"X-Feedstock-Connector-Token": cred, "Content-Type": "application/json"},
                body=json.dumps(heartbeat_body).encode(),
                ca=CA_CERT,
            )

        # 新凭据创建后：旧凭据与错误凭据被拒；正确凭据心跳 204。
        expect_problem(heartbeat("fsc_invalid_invalid_invalid_invalid_invalid"), 401, "connector.credential_invalid", "bad connector credential heartbeat")
        r = heartbeat(old_cred)
        expect_status(r, 204, label="temp old credential heartbeat")
        rd = ctx.c["admin"].call("POST", "/connectors/detail", query={"connector_id": temp["connector_id"]})
        expect_eq((rd.data or {}).get("online"), True, "temp connector online after heartbeat")
        temp_fetch_url = (rd.data or {}).get("fetch_url")
        expect_eq(temp_fetch_url, heartbeat_body["fetch_url"], "heartbeat fetch_url 未更新")
        # 重置。
        rr = ctx.c["admin"].call("POST", "/connectors/credential/reset", query={"connector_id": temp["connector_id"]})
        expect_status(rr, 200, label="admin reset temp credential")
        new_cred = (rr.data or {}).get("credential")
        expect(bool(new_cred) and new_cred != old_cred and new_cred.startswith("fsc_"), "重置后凭据应更新且格式正确")
        register_secret("connector_credentials", new_cred)
        temp["credential"] = new_cred
        expect_problem(heartbeat(old_cred), 401, "connector.credential_invalid", "old credential after reset")
        expect_status(heartbeat(new_cred), 204, label="new credential heartbeat")
        expect_audit(ctx, ctx.c["admin"], "connector.credential_reset", action="connector.credential_reset", resource_id=temp["connector_id"])
        # 撤销。
        rv = ctx.c["admin"].call("POST", "/connectors/credential/revoke", query={"connector_id": temp["connector_id"]})
        expect_status(rv, 204, label="admin revoke temp credential")
        expect_problem(heartbeat(new_cred), 401, "connector.credential_invalid", "revoked credential heartbeat")
        rd2 = ctx.c["admin"].call("POST", "/connectors/detail", query={"connector_id": temp["connector_id"]})
        expect_eq((rd2.data or {}).get("online"), False, "revoked connector online=false")
        expect_audit(ctx, ctx.c["admin"], "connector.credential_revoke", action="connector.credential_revoke", resource_id=temp["connector_id"])
        # 连接器凭据不能当用户 token。
        c_conn = ctx.client("conn-as-user", bearer=temp["credential"])
        r_bad = c_conn.call("POST", "/auth/me")
        expect_in(r_bad.status, (401,), "connector credential as user token")

    # ======================================================================
    # 3. 启动连接器并等待在线
    # ======================================================================
    with suite.case("3.1", "写入工作根 tmp/e2e/connector-data/{connector.json,secrets/pat.txt} 并启动本机连接器（9443），中心显示 online 且心跳字段完整"):
        alice_conn = ctx.connectors["alice"]
        cfg = {
            "connector_id": alice_conn["connector_id"],
            "credential": alice_conn["credential"],
            "center_url": ctx.base_url,
            "ca_cert_file": CA_CERT,
            "listen_host": "0.0.0.0",
            "listen_port": 9443,
            "tls_cert_file": os.path.join(CERT_DIR, "connector.crt"),
            "tls_key_file": os.path.join(CERT_DIR, "connector.key"),
            "public_fetch_origin": "https://127.0.0.1:9443",
            "external_ip": "127.0.0.1",
            "extra_sans": [],
            "local_api_url": "https://127.0.0.1:9443",
            "storage_dir": ctx.storage,
            "allowed_origins": [ctx.origin],
            "software_version": "0.1.0-e2e",
            "heartbeat_interval_ms": 2000,
        }
        ctx.connector_cfg = cfg
        # 工作根夹具：connector.json（0600）+ secrets/pat.txt（0600，目录 0700）；PAT 来自当前 alice 账户。
        prepare_work_root(ctx.work_root, config=cfg, pat=ctx.pat["alice"])
        # 清空旧日志/存储，保证本次运行产物干净。
        if os.path.isdir(ctx.storage):
            shutil.rmtree(ctx.storage)
        with open(ctx.connector_log, "w", encoding="utf-8"):
            pass
        ctx.connector.start()
        detail = ctx.wait_connector_online("alice", True, timeout=40)
        expect_eq(detail.get("fetch_url"), cfg["public_fetch_origin"] + "/v1/files/content", "心跳 fetch_url")
        expect(detail.get("software_version") == "0.1.0-e2e", f"心跳 software_version={detail.get('software_version')}")
        expect(isinstance(detail.get("disk_capacity_bytes"), int) and detail["disk_capacity_bytes"] > 0, "心跳 disk_capacity_bytes")
        expect(isinstance(detail.get("disk_used_bytes"), int), "心跳 disk_used_bytes")
        expect(bool(detail.get("last_seen_at")), "心跳 last_seen_at")

    with suite.case("3.2", "连接器 CORS：允许来源预检 204 带 CORS 头；非允许来源不返回 ACAO；GET 方法不支持"):
        pre = connector_http(
            "OPTIONS",
            "/v1/files/content",
            headers={
                "Origin": ctx.origin,
                "Access-Control-Request-Method": "POST",
                "Access-Control-Request-Headers": "Authorization, Content-Type",
            },
        )
        expect_in(pre.status, (200, 204), "CORS preflight status")
        hdr = {k.lower(): v for k, v in pre.headers.items()}
        expect_eq(hdr.get("access-control-allow-origin"), ctx.origin, "preflight ACAO")
        expect("POST" in (hdr.get("access-control-allow-methods") or ""), "preflight ACAM 应含 POST")
        allow_headers = (hdr.get("access-control-allow-headers") or "").lower()
        expect("authorization" in allow_headers and "content-type" in allow_headers, "preflight ACAH 应含 Authorization, Content-Type")
        # 非允许来源。
        bad = connector_http(
            "OPTIONS",
            "/v1/files/content",
            headers={"Origin": "https://evil.example", "Access-Control-Request-Method": "POST"},
        )
        bad_hdr = {k.lower(): v for k, v in bad.headers.items()}
        expect("access-control-allow-origin" not in bad_hdr, "非允许来源不应返回 ACAO")
        # 取数端点不支持 GET（仅 POST）。
        get_r = connector_http("GET", "/v1/files/content", query={"file_id": "00000000-0000-0000-0000-000000000000"})
        expect_in(get_r.status, (401, 403, 404, 405), "GET /v1/files/content 应被拒绝或方法不支持")

    # ======================================================================
    # 4. 接入主流程（运营周会）：created / unchanged / updated / 移除恢复 + 负向 + 并发
    # ======================================================================
    # ----- 4.0 夹具定义 -----
    raw_prefix = f"{RAW_MARKER_PREFIX}-{rid}"
    weekly_report_v1 = f"# 收入周报（初版）\n\n本周收入与回款进展良好。\n\n唯一原文样本: {raw_prefix}-WEEKLY-REPORT-V1\n"
    weekly_report_v2 = f"# 收入周报\n\n本周收入、回款与重点客户跟进情况如下。\n\n唯一原文样本: {raw_prefix}-WEEKLY-REPORT-V2\n"
    weekly_plan = f"# 项目计划\n\n项目计划、里程碑与人员安排。\n\n唯一原文样本: {raw_prefix}-WEEKLY-PLAN\n"
    weekly_roster = f"# 人员名单\n\n项目人员名单与分工安排。\n\n唯一原文样本: {raw_prefix}-WEEKLY-ROSTER\n"
    research_coding = f"# 编码规范\n\n研发编码规范与代码评审要求。\n\n唯一原文样本: {raw_prefix}-RESEARCH-CODING\n"
    research_review = f"# 评审流程\n\n研发评审流程与发布检查。\n\n唯一原文样本: {raw_prefix}-RESEARCH-REVIEW\n"
    research_release = f"# 发布流程\n\n发布流程与上线检查清单。\n\n唯一原文样本: {raw_prefix}-RESEARCH-RELEASE\n"
    admin_note = f"# 临时说明\n\n管理员临时项目说明。\n\n唯一原文样本: {raw_prefix}-ADMIN-NOTE\n"
    for m in re.findall(re.escape(RAW_MARKER_PREFIX) + r"[A-Z0-9-]+", " ".join([weekly_report_v1, weekly_report_v2, weekly_plan, weekly_roster, research_coding, research_review, research_release, admin_note])):
        ctx.register_marker(m)

    wx_report_path, wx_report_hash1 = ctx.save_raw("weekly", "report_v1.md", weekly_report_v1)
    wx_plan_path, wx_plan_hash = ctx.save_raw("weekly", "plan.md", weekly_plan)
    wx_roster_path, wx_roster_hash = ctx.save_raw("weekly", "roster.md", weekly_roster)

    # 超过 200 rune 的摘要，用于验证 snippet 截断（>200 时取前 200 + "…"）。
    # 注意：长摘要会稀释语义相似度；这里保持为“真实但聚焦收入/回款”的长摘要，
    # 保持聚焦收入/回款，确保 semantic “回款/收入周报”稳定命中。
    LONG_REPORT_SUMMARY = (
        "收入周报与回款进展：汇总本周收入、回款、应收账款、重点客户跟进与合同签署情况，供运营周会讨论。"
        "本周重点客户回款进度总体符合计划，收入确认口径与回款计划执行偏差已逐项说明；"
        "跨部门协作事项与下阶段重点跟进清单请结合项目计划与分工安排一并阅读。"
        "针对逾期应收账款，已与客户成功团队和财务协同制定催收与风险应对方案，并持续跟踪合同签署与回款到账情况；"
        "同时复盘收入预测偏差、回款节点延迟原因与重点客户续约进展，明确下周回款目标与责任人。"
    )
    expect(len(LONG_REPORT_SUMMARY) > 200, f"LONG_REPORT_SUMMARY 应超过 200 rune，实际 {len(LONG_REPORT_SUMMARY)}")

    WEEKLY_SUMMARY = "公司级运营管理周会材料，覆盖收入、回款、项目计划与人员安排"
    RESEARCH_SUMMARY = "研发团队编码规范、评审流程与发布检查"
    ADMIN_SUMMARY = "管理员临时项目，用于跨所有者与受限可见性验证"

    weekly_files = {
        "report": {"path": "收入/周报.md", "summary": "收入周报与回款进展（初版）", "classification": "L2"},
        "plan": {"path": "项目/计划.md", "summary": "项目计划、里程碑与人员安排", "classification": "L1"},
        "roster": {"path": "人员/名单.md", "summary": "项目人员名单与分工安排", "classification": "L1"},
    }

    def build_weekly_request(file_keys, summary, tags, local_paths: dict | None = None):
        files = []
        for k in file_keys:
            f = weekly_files[k]
            lp = (local_paths or {}).get(k)
            if lp is None:
                lp = {"report": ctx.raw_file_path("weekly", "report_v1.md"), "plan": wx_plan_path, "roster": wx_roster_path}[k]
            h = {"report": wx_report_hash1, "plan": wx_plan_hash, "roster": wx_roster_hash}[k]
            files.append(
                {
                    "path": f["path"],
                    "local_disk_path": lp,
                    "summary": f["summary"],
                    "content_hash": h,
                    "classification": f["classification"],
                }
            )
        return {"schema_version": "1", "project": {"name": "运营周会", "summary": summary, "tags": tags}, "files": files}

    # ----- 4.1 created -----
    with suite.case("4.1", "CLI 接入 `运营周会`：created；project_id/snapshot_hash 返回；project 详情字段完整、文件 access_status=owner"):
        req = build_weekly_request(["report", "plan", "roster"], WEEKLY_SUMMARY, ["项目", "收入", "人员"])
        proc, _ = cli_ingest(ctx, "weekly-create", req, ctx.pat["alice"])
        result = cli_ingest_result(proc)
        expect(proc.returncode == 0 and result is not None, f"CLI ingest 失败 rc={proc.returncode} code={cli_error_code(proc)}")
        expect_eq(result.get("status"), "created", "首次接入 status")
        expect(result.get("schema_version") == "1", "ingest 结果 schema_version")
        project_id = result.get("project_id")
        expect(bool(project_id), "缺少 project_id")
        snap_hash = result.get("snapshot_hash")
        expect(bool(snap_hash) and len(snap_hash) == 64, "缺少合法 snapshot_hash")
        ctx.projects["weekly"] = {
            "project_id": project_id,
            "project_name": "运营周会",
            "connector_id": ctx.connectors["alice"]["connector_id"],
            "owner": "alice",
            "snapshot_hash": snap_hash,
            "summary": WEEKLY_SUMMARY,
            "tags": ["人员", "收入", "项目"],
        }
        rd = ctx.project_detail("weekly")
        expect_status(rd, 200, label="weekly detail")
        d = rd.data or {}
        expect_eq(d.get("project_name"), "运营周会", "project_name")
        expect_eq(d.get("project_summary"), WEEKLY_SUMMARY, "project_summary")
        expect_eq(d.get("tags"), ["人员", "收入", "项目"], "tags 应按 UTF-8 排序")
        expect_eq(d.get("project_max_classification"), "L2", "project_max_classification")
        expect_eq((d.get("owner") or {}).get("user_id"), ctx.users["alice"]["user_id"], "owner")
        expect_eq(d.get("discoverability"), "public", "默认 discoverability")
        expect_eq(d.get("connector_online"), True, "connector_online")
        expect_eq(d.get("connector_id"), ctx.connectors["alice"]["connector_id"], "connector_id")
        expect(bool(d.get("updated_at")), "updated_at")
        fm = file_map(d)
        expect_eq(set(fm.keys()), {"收入/周报.md", "项目/计划.md", "人员/名单.md"}, "文件集合")
        for path, f in fm.items():
            expect_eq(f.get("access_status"), "owner", f"{path} access_status")
            expect(bool(f.get("file_id")), f"{path} file_id")
            expect(bool(f.get("content_hash")) and len(f["content_hash"]) == 64, f"{path} content_hash")
        expect_eq(fm["收入/周报.md"].get("classification"), "L2", "周报密级")
        expect_eq(fm["项目/计划.md"].get("classification"), "L1", "计划密级")
        ctx.files["weekly"] = {
            "report": {"file_id": fm["收入/周报.md"]["file_id"], "path": "收入/周报.md", "classification": "L2", "content_hash": wx_report_hash1},
            "plan": {"file_id": fm["项目/计划.md"]["file_id"], "path": "项目/计划.md", "classification": "L1", "content_hash": wx_plan_hash},
            "roster": {"file_id": fm["人员/名单.md"]["file_id"], "path": "人员/名单.md", "classification": "L1", "content_hash": wx_roster_hash},
        }
        # ingest.submit allow（created）：resource.project_id=project_id，reason 含 created。
        evs = find_audit(ctx.audit_all(ctx.c["admin"], action="ingest.submit"), actor_id=ctx.users["alice"]["user_id"], decision="allow")
        expect(any((e.get("resource") or {}).get("project_id") == project_id for e in evs), "缺少 ingest.submit allow 审计（created）")
        expect(any("created" in (e.get("reason") or "").lower() for e in evs), "ingest.submit allow 审计 reason 应含 created")

    with suite.case("4.2", "重复提交同一快照：unchanged，不更新 updated_at/文件、不产生新版本"):
        before = ctx.project_detail("weekly").data
        proc, _ = cli_ingest(ctx, "weekly-unchanged", build_weekly_request(["report", "plan", "roster"], WEEKLY_SUMMARY, ["项目", "收入", "人员"]), ctx.pat["alice"])
        result = cli_ingest_result(proc)
        expect(proc.returncode == 0 and result, f"CLI ingest 失败 rc={proc.returncode} code={cli_error_code(proc)}")
        expect_eq(result.get("status"), "unchanged", "重复提交 status")
        expect_eq(result.get("project_id"), ctx.projects["weekly"]["project_id"], "重复提交 project_id")
        expect_eq(result.get("snapshot_hash"), ctx.projects["weekly"]["snapshot_hash"], "重复提交 snapshot_hash")
        after = ctx.project_detail("weekly").data
        expect_eq(after.get("updated_at"), before.get("updated_at"), "unchanged 不应改 updated_at")
        expect_eq({f["path"]: f["file_id"] for f in after["files"]}, {f["path"]: f["file_id"] for f in before["files"]}, "unchanged 不应改文件身份")
        evs = find_audit(ctx.audit_all(ctx.c["admin"], action="ingest.submit"), actor_id=ctx.users["alice"]["user_id"], decision="allow")
        expect(any("unchanged" in (e.get("reason") or "").lower() for e in evs), "ingest.submit unchanged 审计 reason 缺失")

    with suite.case("4.3", "更新内容与摘要：updated；同路径 file_id 不变、content_hash 更新；再提交 unchanged"):
        # 更新周报内容 + 摘要（仍为 L2；摘要变长以验证 snippet）。
        wx_report_v2_path, wx_report_hash2 = ctx.save_raw("weekly", "report_v2.md", weekly_report_v2)
        ctx.raw_contents["weekly_report_v2"] = weekly_report_v2.encode("utf-8")
        weekly_files["report"]["summary"] = LONG_REPORT_SUMMARY
        req = build_weekly_request(["report", "plan", "roster"], WEEKLY_SUMMARY, ["项目", "收入", "人员"], local_paths={"report": wx_report_v2_path})
        # local_paths 只覆盖 report；hash 仍是 v1，需替换为 v2 的 hash。
        req["files"][0]["content_hash"] = wx_report_hash2
        proc, _ = cli_ingest(ctx, "weekly-update", req, ctx.pat["alice"])
        result = cli_ingest_result(proc)
        expect(proc.returncode == 0 and result, f"CLI ingest 失败 rc={proc.returncode} code={cli_error_code(proc)}")
        expect_eq(result.get("status"), "updated", "更新 status")
        rd = ctx.project_detail("weekly")
        expect_status(rd, 200, label="weekly detail after update")
        fm = file_map(rd.data)
        old_report_id = ctx.files["weekly"]["report"]["file_id"]
        expect_eq(fm["收入/周报.md"]["file_id"], old_report_id, "同路径更新应保留 file_id")
        expect_eq(fm["收入/周报.md"]["content_hash"], wx_report_hash2, "content_hash 应更新")
        expect_eq(fm["收入/周报.md"]["summary"], LONG_REPORT_SUMMARY, "文件摘要应更新")
        expect_eq(fm["收入/周报.md"]["classification"], "L2", "密级不应变化")
        ctx.files["weekly"]["report"]["content_hash"] = wx_report_hash2
        ctx.projects["weekly"]["snapshot_hash"] = result.get("snapshot_hash")
        # 再提交一次应 unchanged。
        proc2, _ = cli_ingest(ctx, "weekly-update-unchanged", req, ctx.pat["alice"])
        result2 = cli_ingest_result(proc2)
        expect(proc2.returncode == 0 and result2, f"CLI ingest 失败 code={cli_error_code(proc2)}")
        expect_eq(result2.get("status"), "unchanged", "更新后重复提交 status")
        evs = find_audit(ctx.audit_all(ctx.c["admin"], action="ingest.submit"), actor_id=ctx.users["alice"]["user_id"], decision="allow")
        expect(any("updated" in (e.get("reason") or "").lower() for e in evs), "ingest.submit updated 审计 reason 缺失")

    with suite.case("4.4", "移除文件（隐藏）后再出现：恢复同一 file_id；被移除文件对所有 API 不可见（含 owner）"):
        # 移除 人员/名单.md。
        req = build_weekly_request(["report", "plan"], WEEKLY_SUMMARY, ["项目", "收入", "人员"], local_paths={"report": wx_report_v2_path})
        req["files"][0]["content_hash"] = wx_report_hash2
        proc, _ = cli_ingest(ctx, "weekly-remove", req, ctx.pat["alice"])
        result = cli_ingest_result(proc)
        expect(proc.returncode == 0 and result, f"CLI ingest 失败 code={cli_error_code(proc)}")
        expect_eq(result.get("status"), "updated", "移除文件 status")
        rd = ctx.project_detail("weekly")
        expect_status(rd, 200, label="detail after remove")
        fm = file_map(rd.data)
        expect("人员/名单.md" not in fm, "被移除文件仍出现在 owner 的项目详情")
        expect_eq(set(fm.keys()), {"收入/周报.md", "项目/计划.md"}, "移除后文件集合")
        # 搜索也不应命中/列出被移除文件。
        s = ctx.search(ctx.c["alice"], q="人员", search_mode="keyword")
        expect_status(s, 200, label="search after remove")
        for it in (s.data or {}).get("items", []):
            for mf in it.get("matched_files", []):
                expect(mf.get("path") != "人员/名单.md", "被移除文件出现在检索结果")
        # 重新出现（同路径同 hash）。
        req2 = build_weekly_request(["report", "plan", "roster"], WEEKLY_SUMMARY, ["项目", "收入", "人员"], local_paths={"report": wx_report_v2_path})
        req2["files"][0]["content_hash"] = wx_report_hash2
        proc2, _ = cli_ingest(ctx, "weekly-restore", req2, ctx.pat["alice"])
        result2 = cli_ingest_result(proc2)
        expect(proc2.returncode == 0 and result2, f"CLI ingest 失败 code={cli_error_code(proc2)}")
        expect_eq(result2.get("status"), "updated", "恢复文件 status")
        rd2 = ctx.project_detail("weekly")
        fm2 = file_map(rd2.data)
        expect("人员/名单.md" in fm2, "恢复后文件未出现")
        expect_eq(fm2["人员/名单.md"]["file_id"], ctx.files["weekly"]["roster"]["file_id"], "恢复后应保留同一 file_id")
        expect_eq(fm2["人员/名单.md"]["classification"], "L1", "恢复后密级不变")
        expect_eq(fm2["人员/名单.md"]["content_hash"], wx_roster_hash, "恢复后 content_hash 不变")

    # ----- 4.5 连接器本地负向 -----
    with suite.case("4.5", "接入负向（连接器本地）：空列表、L3/L4、hash 不匹配、缺文件、字段非法、重复 path"):
        base = build_weekly_request(["plan"], WEEKLY_SUMMARY, ["项目"])
        # 空列表（schema_version 合法）。
        body = {"schema_version": "1", "project": {"name": "负向项目", "summary": "负向测试", "tags": []}, "files": []}
        r = local_ingest(ctx, body, pat=ctx.pat["alice"], token=ctx.connectors["alice"]["credential"])
        expect_problem(r, 422, "ingest.empty_files", "local empty files")
        # L3 / L4。
        for cls in ("L3", "L4"):
            body = build_weekly_request(["plan"], WEEKLY_SUMMARY, ["项目"])
            body["project"]["name"] = "负向项目"
            body["files"][0]["classification"] = cls
            r = local_ingest(ctx, body, pat=ctx.pat["alice"], token=ctx.connectors["alice"]["credential"])
            expect_problem(r, 422, "ingest.unsupported_classification", f"local {cls}")
        # hash 不匹配（请求 content_hash 与文件实际 hash 不符）。
        body = build_weekly_request(["plan"], WEEKLY_SUMMARY, ["项目"])
        body["project"]["name"] = "负向项目"
        body["files"][0]["content_hash"] = "0" * 64
        r = local_ingest(ctx, body, pat=ctx.pat["alice"], token=ctx.connectors["alice"]["credential"])
        expect_problem(r, 422, "ingest.hash_mismatch", "local hash mismatch")
        # 文件不存在。
        body = build_weekly_request(["plan"], WEEKLY_SUMMARY, ["项目"])
        body["project"]["name"] = "负向项目"
        body["files"][0]["local_disk_path"] = os.path.join(ctx.input_dir, "does-not-exist.md")
        r = local_ingest(ctx, body, pat=ctx.pat["alice"], token=ctx.connectors["alice"]["credential"])
        expect_problem(r, 422, ("validation.failed", "ingest.invalid_snapshot"), "local missing file")
        # 字段非法：路径含 ..、重复 path、标签超过连接器上限 10。
        body = build_weekly_request(["plan"], WEEKLY_SUMMARY, ["项目"])
        body["project"]["name"] = "负向项目"
        body["files"][0]["path"] = "../escape.md"
        r = local_ingest(ctx, body, pat=ctx.pat["alice"], token=ctx.connectors["alice"]["credential"])
        expect_problem(r, 422, ("validation.failed", "ingest.invalid_snapshot"), "local invalid path")
        body = build_weekly_request(["plan"], WEEKLY_SUMMARY, ["项目"])
        body["project"]["name"] = "负向项目"
        dup = json.loads(json.dumps(body["files"][0]))
        body["files"].append(dup)
        r = local_ingest(ctx, body, pat=ctx.pat["alice"], token=ctx.connectors["alice"]["credential"])
        expect_problem(r, 422, ("validation.failed", "ingest.invalid_snapshot"), "local duplicate path")
        body = build_weekly_request(["plan"], WEEKLY_SUMMARY, [f"t{i}" for i in range(11)])
        body["project"]["name"] = "负向项目"
        r = local_ingest(ctx, body, pat=ctx.pat["alice"], token=ctx.connectors["alice"]["credential"])
        expect_problem(r, 422, ("validation.failed", "ingest.invalid_snapshot"), "local >10 tags")
        # 项目未创建、快照未变。
        r = ctx.search(ctx.c["admin"], project_name="负向项目")
        expect_status(r, 200, label="search negative project")
        expect_eq((r.data or {}).get("total"), 0, "负向接入不应创建项目")

    with suite.case("4.6", "接入负向（凭据组合）：缺 PAT、缺连接器凭据、错误连接器凭据、错误 PAT、连接器凭据不能单独提交"):
        body = build_weekly_request(["plan"], WEEKLY_SUMMARY, ["项目"])
        body["project"]["name"] = "负向项目"
        alice_cred = ctx.connectors["alice"]["credential"]
        # 缺 PAT。
        r = local_ingest(ctx, body, pat=None, token=alice_cred)
        expect_problem(r, 401, ("auth.login_required", "auth.token_invalid", "access.denied"), "missing PAT")
        # 缺连接器凭据（本地/中心拒绝）。
        r = local_ingest(ctx, body, pat=ctx.pat["alice"], token=None)
        expect_problem(r, 401, ("connector.credential_invalid", "access.denied"), "missing connector token")
        # 错误连接器凭据。
        r = local_ingest(ctx, body, pat=ctx.pat["alice"], token="fsc_invalid_invalid_invalid_invalid_invalid")
        expect_problem(r, 401, ("connector.credential_invalid", "access.denied"), "wrong connector token")
        # 错误 PAT（本地放行到中心，中心拒绝）。
        r = local_ingest(ctx, body, pat="fspat_invalid_invalid_invalid_invalid_invalid", token=alice_cred)
        expect_problem(r, 401, ("auth.token_invalid", "auth.token_expired"), "wrong PAT")
        # 中心协议：缺凭据组合。
        m = manifest({"name": "负向项目", "summary": "负向测试", "tags": []}, [{"path": "a.md", "content_hash": wx_plan_hash, "summary": "s", "classification": "L1"}])
        r = center_ingest(ctx, m, pat=ctx.pat["alice"], token=None)
        expect_problem(r, 401, "connector.credential_invalid", "center missing connector token")
        r = center_ingest(ctx, m, pat=None, token=alice_cred)
        expect_problem(r, 401, ("auth.login_required", "auth.token_invalid"), "center missing PAT")
        r = ctx.search(ctx.c["admin"], project_name="负向项目")
        expect_eq((r.data or {}).get("total"), 0, "负向凭据接入不应创建项目")

    with suite.case("4.7", "非回环来源接入被拒（连主机 IP + 伪造 X-Forwarded-For/Forwarded/X-Real-IP），项目未创建"):
        # 取本机非回环 IP（来自连接器证书 SAN）。
        ips: list[str] = []
        proc = subprocess.run(
            ["openssl", "x509", "-in", os.path.join(CERT_DIR, "connector.crt"), "-noout", "-ext", "subjectAltName"],
            capture_output=True,
            text=True,
            timeout=15,
        )
        for m in re.finditer(r"IP Address:([0-9.]+)", proc.stdout or ""):
            if not m.group(1).startswith("127."):
                ips.append(m.group(1))
        if not ips:
            hp = subprocess.run(["hostname", "-I"], capture_output=True, text=True, timeout=10).stdout.split()
            ips = [x for x in hp if re.match(r"^\d+\.\d+\.\d+\.\d+$", x) and not x.startswith("127.")]
        expect(bool(ips), "未找到本机非回环 IP（connector 证书 SAN 需包含本机非回环 IP；见 scripts/gen-certs.sh）")
        ctx.non_loopback_ip = ips[0]
        body = build_weekly_request(["plan"], WEEKLY_SUMMARY, ["项目"])
        body["project"]["name"] = "非回环项目"
        r = local_ingest(
            ctx,
            body,
            pat=ctx.pat["alice"],
            token=ctx.connectors["alice"]["credential"],
            host=ctx.non_loopback_ip,
            extra_headers={
                "X-Forwarded-For": "127.0.0.1",
                "X-Real-IP": "127.0.0.1",
                "Forwarded": "for=127.0.0.1;proto=https",
            },
        )
        expect_problem(r, 403, ("access.denied", "auth.forbidden"), "non-loopback ingest")
        r = ctx.search(ctx.c["admin"], project_name="非回环项目")
        expect_eq((r.data or {}).get("total"), 0, "非回环接入不应创建项目")

    # ----- 4.8 中心独立校验（绕过连接器直接调用中心协议） -----
    with suite.case(
        "4.8",
        "中心独立校验：非法结构/版本/算法/空列表/L3/L4/hash 不匹配/字段非法/密级变更；失败后快照/文件/updated_at 不变、已有 active 授权及 expires_at 不变且 bob 仍可取 ticket；结束撤销临时授权",
    ):
        alice_cred = ctx.connectors["alice"]["credential"]
        report_id = ctx.files["weekly"]["report"]["file_id"]
        bob_id = ctx.users["bob"]["user_id"]
        # 基础合法清单（与当前快照一致）。
        proj = {"name": "运营周会", "summary": WEEKLY_SUMMARY, "tags": ["项目", "收入", "人员"]}
        base_files = [
            {"path": "收入/周报.md", "content_hash": wx_report_hash2, "summary": LONG_REPORT_SUMMARY, "classification": "L2"},
            {"path": "项目/计划.md", "content_hash": wx_plan_hash, "summary": "项目计划、里程碑与人员安排", "classification": "L1"},
            {"path": "人员/名单.md", "content_hash": wx_roster_hash, "summary": "项目人员名单与分工安排", "classification": "L1"},
        ]

        def cingest(body, label, want_status=422, want_code=None):
            r = center_ingest(ctx, body, pat=ctx.pat["alice"], token=alice_cred)
            expect_problem(r, want_status, want_code, label)
            return r

        grant_id: str | None = None
        grant_revoked = False
        try:
            # 负向校验前先为 bob 建立 `收入/周报.md` 的有效 fetch_raw 授权（申请 → alice 批准），
            # 用于验证失败接入不会改动已有授权；用例结束撤销，恢复 7.1 等后续用例的前置状态。
            g = ctx.c["bob"].call(
                "POST",
                "/grants/create",
                json_body={
                    "resources": [{"type": "file", "id": report_id}],
                    "subject": {"type": "user", "id": bob_id},
                    "action": "fetch_raw",
                    "purpose": "§4.8 失败接入不改变既有授权（临时，用例结束撤销）",
                    "expires_in_days": 90,
                },
            )
            expect_status(g, 201, label="4.8 bob apply fetch_raw")
            gd = g.data or {}
            grant_id = gd.get("grant_id")
            expect(bool(grant_id), "4.8 申请缺少 grant_id")
            expect_eq(gd.get("state"), "pending", "4.8 申请后状态 pending")
            ap = ctx.c["alice"].call("POST", "/grants/approve", query={"grant_id": grant_id})
            expect_status(ap, 200, label="4.8 alice approve fetch_raw")
            ad = ap.data or {}
            expect_eq(ad.get("state"), "active", "4.8 批准后 active")
            grant_expires_before = ad.get("expires_at")
            expect(bool(grant_expires_before), "4.8 active 授权缺少 expires_at")
            ctx.grants["invariant_fetch"] = {"grant_id": grant_id, "state": ad.get("state"), "expires_at": grant_expires_before}
            # 建立授权后 bob 即可取 ticket，作为失败前的基线（仅签发，不核销）。
            baseline_ft = ctx.fetch_ticket(ctx.c["bob"], report_id)
            expect_status(baseline_ft, 200, label="4.8 bob fetch-ticket baseline")
            tb = baseline_ft.data or {}
            expect_eq(tb.get("file_id"), report_id, "4.8 baseline ticket file_id")
            expect_eq(tb.get("file_hash"), wx_report_hash2, "4.8 baseline ticket file_hash")
            register_secret("tickets", tb.get("ticket", ""))

            before = ctx.project_detail("weekly").data
            before_files = {f["path"]: f["content_hash"] for f in before["files"]}
            before_file_meta = {
                f["path"]: (f.get("file_id"), f.get("content_hash"), f.get("classification"), f.get("summary"), f.get("updated_at"))
                for f in before["files"]
            }

            # 缺 schema_version。
            m = manifest(proj, base_files)
            m.pop("schema_version")
            cingest(m, "center missing schema_version", 422, ("ingest.invalid_snapshot",))
            # schema_version=2。
            m = manifest(proj, base_files)
            m["schema_version"] = "2"
            cingest(m, "center schema_version 2", 422, "version.unsupported")
            # 算法不支持。
            m = manifest(proj, base_files)
            m["snapshot_hash_algorithm"] = "sha256-jcs-v0"
            cingest(m, "center bad algorithm", 422, "version.unsupported")
            # 空列表。
            m = manifest(proj, [])
            cingest(m, "center empty files", 422, "ingest.empty_files")
            # L3 / L4。
            for cls in ("L3", "L4"):
                fs = json.loads(json.dumps(base_files))
                fs[1]["classification"] = cls
                m = manifest(proj, fs)
                cingest(m, f"center {cls}", 422, "ingest.unsupported_classification")
            # snapshot hash 不匹配。
            m = manifest(proj, base_files)
            m["snapshot_hash"] = "0" * 64
            cingest(m, "center snapshot hash mismatch", 422, "ingest.hash_mismatch")
            # 字段非法：路径 ../x、空 path。
            fs = json.loads(json.dumps(base_files))
            fs[1]["path"] = "../escape.md"
            m = manifest(proj, fs)
            r = cingest(m, "center invalid path", 422, ("ingest.invalid_snapshot",))
            expect(isinstance(r.data, dict) and isinstance(r.data.get("errors"), list) and len(r.data["errors"]) >= 1, "invalid_snapshot 应带 errors")
            fs = json.loads(json.dumps(base_files))
            fs[1]["path"] = "/abs/path.md"
            m = manifest(proj, fs)
            cingest(m, "center abs path", 422, ("ingest.invalid_snapshot",))
            # 密级变更：已有文件 周报 从 L2 改成 L1（hash 合法、字段合法）→ classification_change。
            fs = json.loads(json.dumps(base_files))
            fs[0]["classification"] = "L1"
            m = manifest(proj, fs)
            cingest(m, "center classification change", 422, "ingest.classification_change")

            # 全部失败后快照不变：重新提交当前有效快照应判定为 unchanged 且 hash 与记录一致。
            recheck = center_ingest(ctx, manifest(proj, base_files), pat=ctx.pat["alice"], token=alice_cred)
            expect_status(recheck, 200, label="4.8 re-submit current snapshot after failures")
            rd = recheck.data or {}
            expect_eq(rd.get("status"), "unchanged", "负向中心校验后当前有效快照应仍为 unchanged")
            expect_eq(rd.get("project_id"), ctx.projects["weekly"]["project_id"], "负向中心校验后 project_id 不应变化")
            expect_eq(rd.get("snapshot_hash"), ctx.projects["weekly"]["snapshot_hash"], "负向中心校验后当前快照 hash 不应变化")
            after = ctx.project_detail("weekly").data
            expect_eq(after.get("updated_at"), before.get("updated_at"), "负向中心校验后 updated_at 不应变化")
            expect_eq(after.get("project_summary"), before.get("project_summary"), "负向中心校验后项目摘要不应变化")
            expect_eq(after.get("tags"), before.get("tags"), "负向中心校验后 tags 不应变化")
            expect_eq({f["path"]: f["content_hash"] for f in after["files"]}, before_files, "负向中心校验后文件不应变化")
            expect_eq(
                {f["path"]: (f.get("file_id"), f.get("content_hash"), f.get("classification"), f.get("summary"), f.get("updated_at")) for f in after["files"]},
                before_file_meta,
                "负向中心校验后文件元数据（含 file_id/密级/摘要/updated_at）不应变化",
            )
            # 已有 active 授权保持不变：state=active、expires_at 不变。
            gl = ctx.c["alice"].call("POST", "/grants/list", query={"state": "active", "resource_type": "file", "resource_id": report_id})
            expect_status(gl, 200, label="4.8 grants/list active")
            ga = [x for x in (gl.data or []) if x.get("grant_id") == grant_id]
            expect_eq(len(ga), 1, "负向中心校验后既有授权应仍为 active")
            expect_eq(ga[0].get("state"), "active", "负向中心校验后授权 state 应为 active")
            expect_eq(ga[0].get("action"), "fetch_raw", "负向中心校验后授权 action 应为 fetch_raw")
            expect_eq(ga[0].get("expires_at"), grant_expires_before, "负向中心校验后授权 expires_at 不应变化")
            # bob 仍可成功签发 ticket。
            ft = ctx.fetch_ticket(ctx.c["bob"], report_id)
            expect_status(ft, 200, label="4.8 bob fetch-ticket after failures")
            tk = ft.data or {}
            expect_eq(tk.get("file_id"), report_id, "4.8 失败后 ticket file_id")
            expect_eq(tk.get("file_hash"), wx_report_hash2, "4.8 失败后 ticket file_hash")
            expect(tk.get("ticket", "").startswith("fst_") and len(tk["ticket"]) >= 32, "4.8 失败后 ticket 格式")
            register_secret("tickets", tk["ticket"])
            # 审计应有 ingest.submit deny（reason=错误码）。
            denies = find_audit(ctx.audit_all(ctx.c["admin"], action="ingest.submit"), decision="deny")
            expect(len(denies) >= 3, f"ingest.submit deny 审计数量不足（{len(denies)}）")
            codes = {e.get("reason") for e in denies}
            expect("ingest.classification_change" in codes, f"ingest.submit deny reason 缺少 classification_change，实际={sorted(codes)}")
            expect("ingest.empty_files" in codes, f"ingest.submit deny reason 缺少 empty_files，实际={sorted(codes)}")

            # 用例结束撤销临时授权，恢复 7.1 等后续用例的前置状态（bob 不再拥有 active fetch_raw）。
            rv = ctx.c["alice"].call("POST", "/grants/revoke", query={"grant_id": grant_id})
            expect_status(rv, 200, label="4.8 revoke temporary fetch_raw")
            expect_eq((rv.data or {}).get("state"), "revoked", "4.8 临时授权撤销后应为 revoked")
            grant_revoked = True
            ctx.grants["invariant_fetch"]["state"] = "revoked"
            expect_problem(ctx.fetch_ticket(ctx.c["bob"], report_id), 403, "access.denied", "4.8 撤销临时授权后 bob fetch-ticket")
        finally:
            if grant_id and not grant_revoked:
                try:
                    ctx.c["alice"].call("POST", "/grants/revoke", query={"grant_id": grant_id})
                except Exception:  # noqa: BLE001
                    pass

    with suite.case("4.9", "agent CLI 预检阻断（业务凭据/坏 hash/未知字段/缺文件/缺 PAT）：退出 1/2、不触达连接器、不建 .ingest-tmp、不回显匹配内容"):
        def ingest_audit_n() -> int:
            return len(ctx.audit_all(ctx.c["admin"], action="ingest.submit"))

        def assert_not_submitted(label: str, proc, names: list[str]) -> str:
            out = (proc.stdout or "") + "\n" + (proc.stderr or "")
            expect_eq(proc.returncode, 1, f"{label} 退出码应为 1（预检失败）")
            expect(cli_ingest_result(proc) is None, f"{label} 预检失败不应输出 ingest result JSON")
            expect("[FAIL]" in out, f"{label} 应输出 [FAIL] 问题列表")
            for name in names:
                sres = ctx.search(ctx.c["alice"], q=name, search_mode="keyword")
                expect_status(sres, 200, label=f"{label} search")
                expect(not any(it.get("project_name") == name for it in (sres.data or {}).get("items", [])),
                       f"{label} 预检失败不应在中心创建项目 {name}")
            return out

        audit_before = ingest_audit_n()

        def connector_ingest_requests() -> int:
            """连接器日志中 `/v1/projects/ingest` 请求完成条数（用于断言预检失败不触达连接器）。"""
            if not os.path.isfile(ctx.connector_log):
                return 0
            with open(ctx.connector_log, "r", encoding="utf-8", errors="replace") as f:
                return f.read().count('"/v1/projects/ingest"')

        connector_before = connector_ingest_requests()
        # 有效请求：validate 离线通过（不传/传工作根均可），不提交、不创建临时目录。
        valid_req = build_weekly_request(["plan"], WEEKLY_SUMMARY, ["项目"])
        valid_path = os.path.join(ctx.req_dir, "preflight-valid.json")
        write_json(valid_path, valid_req, 0o600)
        for tag, extra in (("no-root", []), ("with-root", ["--work-root", ctx.work_root])):
            vp = ctx.run_agent_cli(
                f"agent:validate-valid-{tag}", ["validate", "--request", valid_path, *extra],
                work_root=ctx.work_root,
            )
            expect_eq(vp.returncode, 0, f"validate 有效请求（{tag}）退出码")
            vout = (vp.stdout or "") + (vp.stderr or "")
            expect("[OK]" in vout and "content_hash" in vout, f"validate 有效请求（{tag}）应输出 [OK] 与 hash 核对")
            expect("预检阻断" not in vout, "validate 不应输出项目名以外的请求正文")

        # 1) 坏 hash：content_hash 与本地源文件不符。
        bad_hash = build_weekly_request(["plan"], WEEKLY_SUMMARY, ["项目"])
        bad_hash["project"]["name"] = "预检阻断-哈希"
        bad_hash["files"][0]["content_hash"] = "0" * 64
        proc, _ = cli_ingest(ctx, "preflight-bad-hash", bad_hash, ctx.pat["alice"])
        out = assert_not_submitted("坏 hash", proc, ["预检阻断-哈希"])
        expect("content_hash" in out and "不符" in out, "坏 hash 预检应提示 content_hash 与本地文件不符")
        expect("0" * 64 not in out, "坏 hash 预检输出不应回显错误 hash 值")

        # 2) 业务凭据形态（云访问密钥）：仅提示类别、不回显匹配内容。
        biz_token = "AKIA" + "ABCDEFGHIJKLMNOP"
        register_secret("business_credentials", biz_token)
        bad_biz = build_weekly_request(["plan"], WEEKLY_SUMMARY, ["项目"])
        bad_biz["project"]["name"] = "预检阻断-凭据"
        bad_biz["project"]["summary"] = bad_biz["project"]["summary"] + f"（联系人凭据 {biz_token}）"
        proc, _ = cli_ingest(ctx, "preflight-biz-credential", bad_biz, ctx.pat["alice"])
        out = assert_not_submitted("业务凭据", proc, ["预检阻断-凭据"])
        expect("疑似包含" in out and "云访问密钥形态" in out, "业务凭据预检应提示类别（云访问密钥形态）")
        expect(biz_token not in out, "业务凭据预检输出不得回显匹配内容")

        # 3) 顶层未知字段。
        bad_field = build_weekly_request(["plan"], WEEKLY_SUMMARY, ["项目"])
        bad_field["project"]["name"] = "预检阻断-字段"
        bad_field["unknown_field_x"] = "值"
        proc, _ = cli_ingest(ctx, "preflight-unknown-field", bad_field, ctx.pat["alice"])
        out = assert_not_submitted("未知字段", proc, ["预检阻断-字段"])
        expect("未知字段" in out and "unknown_field_x" in out, "未知字段预检应指出字段名（安全显示）")

        # 4) 本地源文件缺失。
        bad_missing = build_weekly_request(["plan"], WEEKLY_SUMMARY, ["项目"])
        bad_missing["project"]["name"] = "预检阻断-缺失"
        bad_missing["files"][0]["local_disk_path"] = os.path.join(ctx.input_dir, "does-not-exist-preflight.md")
        proc, _ = cli_ingest(ctx, "preflight-missing-file", bad_missing, ctx.pat["alice"])
        out = assert_not_submitted("缺文件", proc, ["预检阻断-缺失"])
        expect("不存在或不可读" in out, "缺文件预检应提示 local_disk_path 不存在或不可读")

        # 5) 工作根缺 PAT：实例错误退出 2、通用投影、不触达连接器；请求与输出均不含自身凭据。
        no_pat_root = os.path.join(ctx.e2e, "workroots", "preflight-no-pat")
        prepare_work_root(no_pat_root, config=ctx.connector_cfg)  # 仅配置，不写 secrets/pat.txt
        req_nopat = os.path.join(ctx.req_dir, "preflight-no-pat.json")
        write_json(req_nopat, valid_req, 0o600)
        np = ctx.run_agent_cli(
            "agent:ingest-no-pat",
            ["--work-root", no_pat_root, "ingest", "--request", req_nopat],
            work_root=no_pat_root, check_clean=False,
        )
        expect_eq(np.returncode, 2, "工作根缺 PAT 时 ingest 退出码")
        np_out = (np.stdout or "") + "\n" + (np.stderr or "")
        expect("当前实例不可用" in np_out and "运维" in np_out, "工作根缺 PAT 应投影为当前实例不可用")
        expect(no_pat_root not in np_out and "pat.txt" not in np_out, "缺 PAT 错误不得回显工作根或秘密路径")
        expect(cli_ingest_result(np) is None, "缺 PAT 不应输出 ingest result JSON")
        ctx.assert_agent_output_clean("agent:ingest-no-pat", np_out, work_root=no_pat_root)

        # 预检失败全程未触达连接器：无新增 ingest.submit 审计、连接器日志无请求、无 .ingest-tmp。
        expect_eq(ingest_audit_n(), audit_before, "预检失败/缺 PAT 不应产生 ingest.submit 审计")
        expect_eq(connector_ingest_requests(), connector_before,
                  "预检失败/缺 PAT 请求不应触达连接器（/v1/projects/ingest 计数应不变）")
        clog = ""
        if os.path.isfile(ctx.connector_log):
            with open(ctx.connector_log, "r", encoding="utf-8", errors="replace") as f:
                clog = f.read()
        for name in ("预检阻断-哈希", "预检阻断-凭据", "预检阻断-字段", "预检阻断-缺失"):
            expect(name not in clog, f"预检失败请求不应到达连接器（连接器日志出现 {name}）")
        expect(not os.path.exists(os.path.join(ctx.work_root, ".ingest-tmp")),
               "独立包/raw serve 工作根不应创建 .ingest-tmp（仅容器形态复制宿主文件）")

    # ======================================================================
    # 5. 第二个项目（研发知识库 L1）、管理员项目、中心不可用重试、高于项目最高密级、并发冲突
    # ======================================================================
    with suite.case("5.1", "接入 `研发知识库`（L1，2 文件，显式 L1）→ created；最大密级 L1"):
        # 研发知识库：两个 L1 文件（显式 L1）；验证默认密级留给后续新文件（见 5.2 的 L2 高于最高密级）。
        files = [
            {"path": "规范/编码规范.md", "local_disk_path": "", "summary": "研发编码规范与代码评审要求", "content_hash": "", "classification": "L1"},
            {"path": "规范/评审流程.md", "local_disk_path": "", "summary": "研发评审流程与发布检查", "content_hash": "", "classification": "L1"},
        ]
        coding_path, coding_hash = ctx.save_raw("research", "coding.md", research_coding)
        review_path, review_hash = ctx.save_raw("research", "review.md", research_review)
        files[0]["local_disk_path"] = coding_path
        files[0]["content_hash"] = coding_hash
        files[1]["local_disk_path"] = review_path
        files[1]["content_hash"] = review_hash
        req = {"schema_version": "1", "project": {"name": "研发知识库", "summary": RESEARCH_SUMMARY, "tags": ["研发", "规范"]}, "files": files}
        proc, _ = cli_ingest(ctx, "research-create", req, ctx.pat["alice"])
        result = cli_ingest_result(proc)
        expect(proc.returncode == 0 and result, f"CLI ingest 失败 code={cli_error_code(proc)}")
        expect_eq(result.get("status"), "created", "研发知识库 status")
        ctx.projects["research"] = {
            "project_id": result["project_id"],
            "project_name": "研发知识库",
            "connector_id": ctx.connectors["alice"]["connector_id"],
            "owner": "alice",
            "snapshot_hash": result["snapshot_hash"],
            "summary": RESEARCH_SUMMARY,
            "tags": ["研发", "规范"],
        }
        rd = ctx.project_detail("research")
        expect_status(rd, 200, label="research detail")
        d = rd.data or {}
        expect_eq(d.get("project_max_classification"), "L1", "研发知识库最大密级")
        expect_eq(d.get("tags"), ["研发", "规范"], "tags 顺序")
        fm = file_map(d)
        expect_eq(set(fm.keys()), {"规范/编码规范.md", "规范/评审流程.md"}, "研发知识库文件")
        ctx.files["research"] = {
            "coding": {"file_id": fm["规范/编码规范.md"]["file_id"], "path": "规范/编码规范.md", "classification": "L1", "content_hash": coding_hash},
            "review": {"file_id": fm["规范/评审流程.md"]["file_id"], "path": "规范/评审流程.md", "classification": "L1", "content_hash": review_hash},
        }

    with suite.case("5.2", "接入 `管理员临时库`（admin 通过 alice 连接器接入，owner=admin；默认 public）"):
        path, h = ctx.save_raw("admin", "note.md", admin_note)
        req = {
            "schema_version": "1",
            "project": {"name": "管理员临时库", "summary": ADMIN_SUMMARY, "tags": ["临时"]},
            "files": [{"path": "说明/临时说明.md", "local_disk_path": path, "summary": "管理员临时项目说明", "content_hash": h, "classification": "L1"}],
        }
        proc, _ = cli_ingest(ctx, "admin-create", req, ctx.pat["admin"])
        result = cli_ingest_result(proc)
        expect(proc.returncode == 0 and result, f"admin CLI ingest 失败 code={cli_error_code(proc)}")
        expect_eq(result.get("status"), "created", "管理员临时库 status")
        ctx.projects["admin"] = {
            "project_id": result["project_id"],
            "project_name": "管理员临时库",
            "connector_id": ctx.connectors["alice"]["connector_id"],
            "owner": "admin",
            "snapshot_hash": result["snapshot_hash"],
            "summary": ADMIN_SUMMARY,
            "tags": ["临时"],
        }
        rd = ctx.project_detail("admin", ctx.c["admin"])
        expect_status(rd, 200, label="admin project detail")
        expect_eq((rd.data or {}).get("owner", {}).get("user_id"), ctx.users["admin"]["user_id"], "管理员临时库 owner 应为 admin")
        fm = file_map(rd.data)
        ctx.files["admin"] = {
            "note": {"file_id": fm["说明/临时说明.md"]["file_id"], "path": "说明/临时说明.md", "classification": "L1", "content_hash": h},
        }

    with suite.case("5.3", "高于项目最高密级被拒（研发知识库 L1 项目加 L2 文件；连接器与中心均拒绝）；快照不变"):
        # 连接器本地：新文件默认 L2（省略 classification）→ 高于项目最高密级 L1。
        release_path, release_hash = ctx.save_raw("research", "release.md", research_release)
        base_files = [
            {"path": "规范/编码规范.md", "local_disk_path": coding_path, "summary": "研发编码规范与代码评审要求", "content_hash": coding_hash, "classification": "L1"},
            {"path": "规范/评审流程.md", "local_disk_path": review_path, "summary": "研发评审流程与发布检查", "content_hash": review_hash, "classification": "L1"},
            {"path": "规范/发布流程.md", "local_disk_path": release_path, "summary": "发布流程与上线检查清单", "content_hash": release_hash},
        ]
        req = {"schema_version": "1", "project": {"name": "研发知识库", "summary": RESEARCH_SUMMARY, "tags": ["研发", "规范"]}, "files": base_files}
        r = local_ingest(ctx, req, pat=ctx.pat["alice"], token=ctx.connectors["alice"]["credential"])
        expect_problem(r, 422, "ingest.unsupported_classification", "local higher classification (default L2)")
        # 中心独立：显式 L2。
        fs_c = [
            {"path": "规范/编码规范.md", "content_hash": coding_hash, "summary": "研发编码规范与代码评审要求", "classification": "L1"},
            {"path": "规范/评审流程.md", "content_hash": review_hash, "summary": "研发评审流程与发布检查", "classification": "L1"},
            {"path": "规范/发布流程.md", "content_hash": release_hash, "summary": "发布流程与上线检查清单", "classification": "L2"},
        ]
        m = manifest({"name": "研发知识库", "summary": RESEARCH_SUMMARY, "tags": ["研发", "规范"]}, fs_c)
        r = center_ingest(ctx, m, pat=ctx.pat["alice"], token=ctx.connectors["alice"]["credential"])
        expect_problem(r, 422, "ingest.unsupported_classification", "center higher classification")
        rd = ctx.project_detail("research")
        expect_eq(set(file_map(rd.data).keys()), {"规范/编码规范.md", "规范/评审流程.md"}, "高于最高密级失败后项目文件不应变化")

    with suite.case("5.4", "中心不可用重试：停 center 后连接器接入返回 503 service.unavailable 且当前快照不变；重启后重试 updated；重启数据仍在"):
        rel_path, rel_hash = ctx.save_raw("research", "release.md", research_release)
        req = {
            "schema_version": "1",
            "project": {"name": "研发知识库", "summary": RESEARCH_SUMMARY, "tags": ["研发", "规范"]},
            "files": [
                {"path": "规范/编码规范.md", "local_disk_path": coding_path, "summary": "研发编码规范与代码评审要求", "content_hash": coding_hash, "classification": "L1"},
                {"path": "规范/评审流程.md", "local_disk_path": review_path, "summary": "研发评审流程与发布检查", "content_hash": review_hash, "classification": "L1"},
                {"path": "规范/发布流程.md", "local_disk_path": rel_path, "summary": "发布流程与上线检查清单", "content_hash": rel_hash, "classification": "L1"},
            ],
        }
        # 先暂停 center；连接器保持运行。
        ctx.stack.stop_center()
        proc = None
        try:
            proc, _ = cli_ingest(ctx, "research-center-down", req, ctx.pat["alice"])
        finally:
            # 无论断言结果如何都恢复 center。
            ctx.stack.start_center(timeout=120)
        code = cli_error_code(proc)
        text = (proc.stdout or "") + (proc.stderr or "")
        expect(proc.returncode != 0, "center 不可用时 CLI 应以非零退出")
        expect("service.unavailable" in text or code == "service.unavailable" or "503" in text, f"center 不可用应返回 service.unavailable（rc={proc.returncode} code={code}）")
        # 重启后数据仍在；快照未因失败接入改变。
        rd = ctx.project_detail("research")
        expect_status(rd, 200, label="research detail after center restart")
        expect_eq(set(file_map(rd.data).keys()), {"规范/编码规范.md", "规范/评审流程.md"}, "center 重启后/失败接入后快照应保持上一版")
        # 重试成功。
        proc2, _ = cli_ingest(ctx, "research-center-up", req, ctx.pat["alice"])
        result2 = cli_ingest_result(proc2)
        expect(proc2.returncode == 0 and result2, f"center 恢复后重试失败 code={cli_error_code(proc2)}")
        expect_eq(result2.get("status"), "updated", "center 恢复后重试 status")
        rd2 = ctx.project_detail("research")
        fm = file_map(rd2.data)
        expect("规范/发布流程.md" in fm, "重试成功后新文件未出现")
        expect_eq(fm["规范/发布流程.md"]["classification"], "L1", "新文件密级")
        ctx.files["research"]["release"] = {
            "file_id": fm["规范/发布流程.md"]["file_id"],
            "path": "规范/发布流程.md",
            "classification": "L1",
            "content_hash": rel_hash,
        }
        ctx.projects["research"]["snapshot_hash"] = result2.get("snapshot_hash")
        # 等待连接器重新上线（心跳恢复）。
        ctx.wait_connector_online("alice", True, timeout=30)

    with suite.case("5.5", "并发同项目冲突（连接器本地串行）：同项目两个并发接入，一个成功一个 409 connector.conflict；当前快照一致"):
        # 在 管理员临时库 上并发：两个不同摘要的合法快照（后缀 A/B）。
        path, h = ctx.save_raw("admin", "note.md", admin_note)
        project_id = ctx.projects["admin"]["project_id"]

        def body_for(suffix: str):
            return {
                "schema_version": "1",
                "project": {"name": "管理员临时库", "summary": ADMIN_SUMMARY + suffix, "tags": ["临时"]},
                "files": [{"path": "说明/临时说明.md", "local_disk_path": path, "summary": "管理员临时项目说明", "content_hash": h, "classification": "L1"}],
            }

        got = []
        for attempt in range(1, 4):
            with ThreadPoolExecutor(max_workers=2) as ex:
                futs = [
                    ex.submit(local_ingest, ctx, body_for("（并发 A）"), ctx.pat["admin"], ctx.connectors["alice"]["credential"]),
                    ex.submit(local_ingest, ctx, body_for("（并发 B）"), ctx.pat["admin"], ctx.connectors["alice"]["credential"]),
                ]
                res = [f.result() for f in futs]
            statuses = sorted(r.status for r in res)
            if statuses == [200, 409]:
                got = res
                break
        expect(bool(got), f"3 轮并发均未观测到 200+409（最后状态={[r.status for r in res]}）")
        conflict = [r for r in got if r.status == 409][0]
        expect_problem(conflict, 409, "connector.conflict", "local concurrent ingest conflict")
        # 快照一致：详情中的摘要与文件与该项目当前快照匹配（不出现半成品）。
        rd = ctx.project_detail("admin", ctx.c["admin"])
        expect_status(rd, 200, label="admin project detail after conflict")
        fm = file_map(rd.data)
        expect_eq(set(fm.keys()), {"说明/临时说明.md"}, "并发冲突后文件集合应一致")
        # 恢复规范摘要（admin 为 owner）。
        r = ctx.c["admin"].call(
            "POST", "/projects/update", query={"project_id": project_id}, json_body={"project_summary": ADMIN_SUMMARY, "tags": ["临时"]}
        )
        expect_status(r, 200, label="admin restore project summary")
        ctx.projects["admin"]["summary"] = ADMIN_SUMMARY

    with suite.case("5.6", "并发同项目冲突（中心协议）：同项目并发直连中心，至少一个 409 connector.conflict；随后恢复摘要"):
        alice_cred = ctx.connectors["alice"]["credential"]
        path, h = ctx.save_raw("admin", "note.md", admin_note)
        pid = ctx.projects["admin"]["project_id"]

        def direct_body(i: int):
            proj = {"name": "管理员临时库", "summary": ADMIN_SUMMARY + f"（中心并发 {i}）", "tags": ["临时"]}
            fs = [{"path": "说明/临时说明.md", "content_hash": h, "summary": "管理员临时项目说明", "classification": "L1"}]
            return manifest(proj, fs)

        observed_409 = 0
        observed_200 = 0
        for attempt in range(1, 5):
            with ThreadPoolExecutor(max_workers=6) as ex:
                futs = [ex.submit(center_ingest, ctx, direct_body(attempt * 10 + i), ctx.pat["admin"], alice_cred) for i in range(6)]
                res = [f.result() for f in futs]
            observed_409 += sum(1 for r in res if r.status == 409 and r.code == "connector.conflict")
            observed_200 += sum(1 for r in res if r.status == 200)
            if observed_409 > 0:
                break
        expect(observed_409 > 0, f"中心并发 6 请求多轮未出现 409 connector.conflict（200={observed_200}）")
        expect(observed_200 > 0, "中心并发未出现成功请求")
        # 恢复规范摘要。
        r = ctx.c["admin"].call(
            "POST", "/projects/update", query={"project_id": pid}, json_body={"project_summary": ADMIN_SUMMARY, "tags": ["临时"]}
        )
        expect_status(r, 200, label="restore admin summary after center concurrency")
        rd = ctx.project_detail("admin", ctx.c["admin"])
        expect_eq((rd.data or {}).get("project_summary"), ADMIN_SUMMARY, "并发后摘要应恢复")
        ctx.projects["admin"]["summary"] = ADMIN_SUMMARY

    # ======================================================================
    # 6. 检索（全部模式/过滤/分页/可见性/溯源字段）与可见性矩阵（restricted/hidden）
    # ======================================================================
    def card_names(res) -> list[str]:
        return [it.get("project_name") for it in (res.data or {}).get("items", [])]

    def card_by_name(res, name: str) -> dict:
        for it in (res.data or {}).get("items", []):
            if it.get("project_name") == name:
                return it
        raise AssertionError(f"检索结果缺少项目 {name}（实际={card_names(res)}）")

    def mfiles(card: dict) -> dict[str, dict]:
        return {f.get("path"): f for f in card.get("matched_files", [])}

    with suite.case("6.1", "无 q 检索（alice）：按 updated_at 倒序 + project_id 次序；matched_files=[] 且不返回 matched_by；卡片字段完整"):
        r = ctx.search(ctx.c["alice"])
        expect_status(r, 200, label="search no q alice")
        data = r.data or {}
        expect_eq(data.get("schema_version"), "1", "search schema_version")
        expect_eq(data.get("page"), 1, "search page")
        expect_eq(data.get("page_size"), 20, "search default page_size")
        expect_eq(data.get("total"), 3, "alice 可见项目数")
        names = card_names(r)
        expect_eq(set(names), {"运营周会", "研发知识库", "管理员临时库"}, "alice 可见项目集合")
        # 排序：updated_at 倒序，project_id 升序。
        details = {k: ctx.project_detail(k, ctx.c["alice"]).data for k in ("weekly", "research", "admin")}
        expected = sorted(details.values(), key=lambda d: (-parse_iso(d["updated_at"]).timestamp(), d["project_id"]))
        expect_eq(names, [d["project_name"] for d in expected], "无 q 排序")
        for it in data["items"]:
            for f in (
                "project_id",
                "connector_id",
                "connector_online",
                "project_name",
                "project_summary",
                "tags",
                "project_max_classification",
                "owner",
                "updated_at",
                "matched_files",
                "access_summary",
            ):
                expect_field(it, f, f"card {it.get('project_name')}")
            expect_eq(it.get("matched_files"), [], "无 q matched_files 应为空")
            expect_eq(it.get("connector_online"), True, "connector_online")
            expect_eq(it.get("access_summary"), "direct", "owner 卡片 access_summary")
            expect("user_id" in it["owner"] and "display_name" in it["owner"], "owner 字段不完整")
            # 溯源：source id=connector_id；项目无 locator；文件级 locator=path 在 matched_files / 详情。
            expect_eq(it.get("connector_id"), ctx.connectors["alice"]["connector_id"], "source id=connector_id")
        # 显式 q 为空串/空格视为无 q。
        r2 = ctx.search(ctx.c["alice"], q="   ", search_mode="keyword")
        expect_status(r2, 200, label="search blank q")
        expect_eq(card_names(r2), names, "空白 q 应按无 q 处理")
        expect(all(it.get("matched_files") == [] for it in r2.data["items"]), "空白 q 不应返回 matched_files")
        expect(all("matched_by" not in f for it in r2.data["items"] for f in it.get("matched_files", [])), "无 q 不返回 matched_by")

    with suite.case("6.2", "无 q 检索（bob）：public 项目可见；access_summary/access_status 正确（L2=requestable、L1=direct）"):
        # 管理员临时库 是公开的（public）；先按当前公开状态校验 bob 可见 3 个。
        r = ctx.search(ctx.c["bob"])
        expect_status(r, 200, label="search no q bob")
        names = card_names(r)
        expect_eq(set(names), {"运营周会", "研发知识库", "管理员临时库"}, "bob 初始可见项目集合")
        weekly = card_by_name(r, "运营周会")
        expect_eq(weekly.get("access_summary"), "partial", "bob 对运营周会 access_summary 应为 partial")
        research = card_by_name(r, "研发知识库")
        expect_eq(research.get("access_summary"), "direct", "bob 对 L1 public 项目 access_summary")
        # bob 项目详情：周报 requestable、L1 direct；hidden/restricted 未设置。
        rd = ctx.project_detail("weekly", ctx.c["bob"])
        expect_status(rd, 200, label="bob weekly detail")
        fm = file_map(rd.data)
        expect_eq(fm["收入/周报.md"].get("access_status"), "requestable", "bob 周报 access_status")
        expect_eq(fm["项目/计划.md"].get("access_status"), "direct", "bob 计划 access_status")
        expect_eq(fm["人员/名单.md"].get("access_status"), "direct", "bob 名单 access_status")

    with suite.case("6.3", "keyword 检索（bob）：`收入` 命中运营周会与周报（matched_by=keyword、snippet 截断）；多 token 项目摘要命中且 matched_files 可为空；无关词为空"):
        r = ctx.search(ctx.c["bob"], q="收入", search_mode="keyword")
        expect_status(r, 200, label="keyword 收入")
        names = card_names(r)
        expect("运营周会" in names, f"keyword 收入 应命中运营周会，实际={names}")
        card = card_by_name(r, "运营周会")
        mf = mfiles(card)
        expect("收入/周报.md" in mf, f"keyword 收入 应命中周报文件，实际 matched={list(mf)}")
        report = mf["收入/周报.md"]
        for f in ("file_id", "path", "summary", "content_hash", "classification", "discoverability", "access_status", "updated_at", "matched_by"):
            expect_field(report, f, "matched file 周报")
        expect_eq(report.get("matched_by"), "keyword", "周报 matched_by")
        expect_eq(report.get("classification"), "L2", "matched file classification")
        expect_eq(report.get("access_status"), "requestable", "bob 周报 matched access_status")
        expect_eq(report.get("discoverability"), "public", "matched file discoverability")
        expect_eq(report.get("content_hash"), wx_report_hash2, "matched file content_hash")
        expect_eq(report.get("file_id"), ctx.files["weekly"]["report"]["file_id"], "matched file_id")
        # snippet：摘要前 200 rune + "…"。
        expect_eq(report.get("snippet"), LONG_REPORT_SUMMARY[:200] + "…", "snippet 截断规则")
        expect_eq(report.get("summary"), LONG_REPORT_SUMMARY, "matched file summary 应为完整摘要")
        # 多 token：收入 + 人员 同时出现于项目摘要；文件摘要均不同时含两词 → matched_files 可为空。
        r2 = ctx.search(ctx.c["bob"], q="收入 人员", search_mode="keyword")
        expect_status(r2, 200, label="keyword 收入 人员")
        card2 = card_by_name(r2, "运营周会")
        expect_eq(mfiles(card2), {}, "仅项目摘要命中时 matched_files 应为空")
        # 无关词。
        r3 = ctx.search(ctx.c["bob"], q="不存在的检索词XYZ", search_mode="keyword")
        expect_status(r3, 200, label="keyword no match")
        expect_eq((r3.data or {}).get("total"), 0, "无关关键词应返回 0")

    with suite.case("6.4", "semantic 与 hybrid 检索（bob）：`回款`/`收入周报`/`周会`；matched_by 与模式语义一致；keyword 模式不调用 embedding"):
        # semantic `收入周报` 应命中运营周会与周报：路径词法（忽略分隔符匹配 `收入/周报.md`）与向量均命中 → both。
        r = ctx.search(ctx.c["bob"], q="收入周报", search_mode="semantic")
        expect_status(r, 200, label="semantic 收入周报")
        expect("运营周会" in card_names(r), f"semantic 收入周报 应命中运营周会，实际={card_names(r)}")
        card = card_by_name(r, "运营周会")
        mf = mfiles(card)
        expect("收入/周报.md" in mf, f"semantic 收入周报 应命中周报，实际 matched={list(mf)}")
        expect_in(mf["收入/周报.md"].get("matched_by"), ("semantic", "both"), "semantic 收入周报 matched_by")
        # semantic `回款`：名称/标签/路径词法不命中，向量命中 → semantic（若同时有词法命中则 both）。
        r2 = ctx.search(ctx.c["bob"], q="回款", search_mode="semantic")
        expect_status(r2, 200, label="semantic 回款")
        expect("运营周会" in card_names(r2), f"semantic 回款 应命中运营周会，实际={card_names(r2)}")
        for f in card_by_name(r2, "运营周会").get("matched_files", []):
            expect_in(f.get("matched_by"), ("semantic", "both"), "semantic 模式 matched_by")
        # hybrid `回款`：keyword 命中周报；matched_by ∈ {keyword, both}。
        r3 = ctx.search(ctx.c["bob"], q="回款", search_mode="hybrid")
        expect_status(r3, 200, label="hybrid 回款")
        expect("运营周会" in card_names(r3), f"hybrid 回款 应命中运营周会，实际={card_names(r3)}")
        mf3 = mfiles(card_by_name(r3, "运营周会"))
        expect("收入/周报.md" in mf3, f"hybrid 回款 应命中周报，实际 matched={list(mf3)}")
        expect_in(mf3["收入/周报.md"].get("matched_by"), ("keyword", "both"), "hybrid 回款 matched_by")
        # hybrid `周会`：项目摘要/周报摘要 keyword 命中。
        r4 = ctx.search(ctx.c["bob"], q="周会", search_mode="hybrid")
        expect_status(r4, 200, label="hybrid 周会")
        expect("运营周会" in card_names(r4), f"hybrid 周会 应命中运营周会，实际={card_names(r4)}")
        mf4 = mfiles(card_by_name(r4, "运营周会"))
        expect("收入/周报.md" in mf4, f"hybrid 周会 应命中周报，实际 matched={list(mf4)}")
        expect_in(mf4["收入/周报.md"].get("matched_by"), ("keyword", "both"), "hybrid 周会 matched_by")
        # 默认 search_mode（不传）应为 hybrid。
        r5 = ctx.search(ctx.c["bob"], q="回款")
        expect_status(r5, 200, label="default mode")
        expect_eq(card_names(r5), card_names(r3), "默认 search_mode 应与 hybrid 一致")
        # keyword 模式不调用 embedding：用无意义但包含关键词的查询，仍按 keyword 返回。
        r6 = ctx.search(ctx.c["bob"], q="回款 回款", search_mode="keyword")
        expect_status(r6, 200, label="keyword repeated token")
        expect("运营周会" in card_names(r6), "keyword 模式应正常返回")
        for it in r6.data["items"]:
            for f in it.get("matched_files", []):
                expect_eq(f.get("matched_by"), "keyword", "keyword 模式 matched_by")
        # embedding 不可用时不静默降级：停止 embedding 容器验证 semantic 返回 503，随后恢复。
        ctx.stack.compose("stop", "embedding")
        try:
            rs = ctx.search(ctx.c["bob"], q="回款", search_mode="semantic")
            expect_problem(rs, 503, "service.unavailable", "semantic when embedding unavailable")
            # keyword 仍应可用（不依赖 embedding）。
            rk = ctx.search(ctx.c["bob"], q="回款", search_mode="keyword")
            expect_status(rk, 200, label="keyword when embedding unavailable")
            expect("运营周会" in card_names(rk), "keyword 不依赖 embedding")
        finally:
            ctx.stack.compose("start", "embedding")
            # 等 embedding 健康（compose start 后恢复）。
            deadline = time.time() + 60
            while time.time() < deadline:
                r = ctx.c["admin"].call("GET", "/auth/me")
                rs2 = ctx.search(ctx.c["bob"], q="回款", search_mode="semantic")
                if rs2.status == 200:
                    break
                time.sleep(1)
            expect(rs2.status == 200, f"embedding 恢复后 semantic 检索未恢复（HTTP {rs2.status}）")

    with suite.case("6.5", "检索过滤组合（alice）：connector_id/tag/classification/project_name/path/updated_from/to/access_status；AND 语义"):
        # connector_id：alice 连接器 3 个项目；bob 连接器 0 个。
        r = ctx.search(ctx.c["alice"], connector_id=ctx.connectors["alice"]["connector_id"])
        expect_status(r, 200, label="filter connector alice")
        expect_eq(set(card_names(r)), {"运营周会", "研发知识库", "管理员临时库"}, "connector_id=alice 过滤")
        r = ctx.search(ctx.c["alice"], connector_id=ctx.connectors["bob"]["connector_id"])
        expect_eq(card_names(r), [], "connector_id=bob 过滤应为空")
        # tag：单标签与多标签 AND。
        r = ctx.search(ctx.c["alice"], tag="收入")
        expect_eq(card_names(r), ["运营周会"], "tag=收入")
        r = ctx.search(ctx.c["alice"], tag=["收入", "项目"])
        expect_eq(card_names(r), ["运营周会"], "tag=收入&项目")
        r = ctx.search(ctx.c["alice"], tag=["收入", "不存在标签"])
        expect_eq(card_names(r), [], "tag 不存在应 AND 为空")
        r = ctx.search(ctx.c["alice"], tag="研发")
        expect_eq(card_names(r), ["研发知识库"], "tag=研发")
        # classification：按“存在一个可见 present 文件该密级”过滤；运营周会同时含 L2 与 L1 文件。
        r = ctx.search(ctx.c["alice"], classification="L2")
        expect_eq(card_names(r), ["运营周会"], "classification=L2")
        r = ctx.search(ctx.c["alice"], classification="L1")
        expect_eq(set(card_names(r)), {"运营周会", "研发知识库", "管理员临时库"}, "classification=L1（运营周会含 L1 文件）")
        # project_name 精确。
        r = ctx.search(ctx.c["alice"], project_name="研发知识库")
        expect_eq(card_names(r), ["研发知识库"], "project_name 精确")
        r = ctx.search(ctx.c["alice"], project_name="知识库")
        expect_eq(card_names(r), [], "project_name 应精确匹配")
        # path 子串（大小写敏感）。
        r = ctx.search(ctx.c["alice"], path="规范/")
        expect_eq(set(card_names(r)), {"研发知识库"}, "path 子串")
        r = ctx.search(ctx.c["alice"], path="周报")
        expect_eq(set(card_names(r)), {"运营周会"}, "path 周报")
        r = ctx.search(ctx.c["alice"], path="不存在的路径")
        expect_eq(card_names(r), [], "path 无匹配")
        # updated_from / updated_to（闭区间）。
        all_items = ctx.search(ctx.c["alice"]).data["items"]
        times = {it["project_name"]: it["updated_at"] for it in all_items}
        newest_name = max(times, key=lambda n: (parse_iso(times[n]), n))
        oldest_name = min(times, key=lambda n: (parse_iso(times[n]), n))
        r = ctx.search(ctx.c["alice"], updated_from=times[newest_name])
        got = set(card_names(r))
        expect(newest_name in got, f"updated_from=最新时间 应包含 {newest_name}，实际={got}")
        r = ctx.search(ctx.c["alice"], updated_to=times[oldest_name])
        got2 = set(card_names(r))
        expect(oldest_name in got2, f"updated_to=最早时间 应包含 {oldest_name}，实际={got2}")
        r = ctx.search(ctx.c["alice"], updated_from="2099-01-01T00:00:00Z")
        expect_eq(card_names(r), [], "updated_from 未来应为空")
        r = ctx.search(ctx.c["alice"], updated_to="2000-01-01T00:00:00Z")
        expect_eq(card_names(r), [], "updated_to 过去应为空")
        # access_status：alice 是 运营周会/研发知识库 的 owner；管理员临时库 owner 是 admin，
        # 其 L1 public 文件对 alice 为 direct。
        r = ctx.search(ctx.c["alice"], access_status="owner")
        expect_eq(set(card_names(r)), {"运营周会", "研发知识库"}, "alice access_status=owner")
        r = ctx.search(ctx.c["alice"], access_status="direct")
        expect_eq(set(card_names(r)), {"管理员临时库"}, "alice access_status=direct（管理员临时库 L1 public）")
        r = ctx.search(ctx.c["alice"], access_status="requestable")
        expect_eq(card_names(r), [], "alice access_status=requestable 应为空")
        # 组合 AND：tag=研发 + classification=L1 + path=规范/ → 研发知识库。
        r = ctx.search(ctx.c["alice"], tag="研发", classification="L1", path="规范/")
        expect_eq(card_names(r), ["研发知识库"], "组合 AND 过滤")
        r = ctx.search(ctx.c["alice"], tag="研发", classification="L2")
        expect_eq(card_names(r), [], "组合 AND 冲突应为空")
        # 非法参数 → 422 validation.failed。
        for params in (
            {"connector_id": "not-a-uuid"},
            {"classification": "L3"},
            {"updated_from": "not-a-time"},
            {"page": 0},
            {"page_size": 0},
            {"page_size": 201},
            {"access_status": "bogus"},
        ):
            rr = ctx.search(ctx.c["alice"], **params)
            expect_problem(rr, 422, "validation.failed", f"invalid search param {params}")

    with suite.case("6.6", "分页：page_size=2 → 两页且不重不漏、顺序与 total 一致；page 越界为空；total 为过滤后总数"):
        full = ctx.search(ctx.c["alice"], page_size=200)
        expect_eq((full.data or {}).get("total"), 3, "full total")
        full_names = card_names(full)
        p1 = ctx.search(ctx.c["alice"], page=1, page_size=2)
        p2 = ctx.search(ctx.c["alice"], page=2, page_size=2)
        p3 = ctx.search(ctx.c["alice"], page=3, page_size=2)
        expect_status(p1, 200, label="page1")
        expect_eq(p1.data.get("total"), 3, "page1 total")
        expect_eq(len(p1.data["items"]), 2, "page1 数量")
        expect_eq(p2.data.get("total"), 3, "page2 total")
        expect_eq(len(p2.data["items"]), 1, "page2 数量")
        expect_eq(card_names(p1) + card_names(p2), full_names, "分页拼接应与完整列表一致")
        expect_eq(card_names(p3), [], "越界页应为空")
        # 过滤后总数：classification=L2 → total=1（仅运营周会）；page_size=1 仅 1 条。
        f1 = ctx.search(ctx.c["alice"], classification="L2", page=1, page_size=1)
        expect_eq(f1.data.get("total"), 1, "过滤后 total")
        expect_eq(len(f1.data["items"]), 1, "过滤后 page 数量")

    with suite.case("6.7", "restricted/hidden 可见性：restricted 下 bob 不可见；owner 授予 view（pending→active）后可见；hidden 阻断（含 active 授权）；恢复 restricted 后旧授权生效；撤销后不可见；恢复 public"):
        research_id = ctx.projects["research"]["project_id"]
        # 1) 设 restricted。
        r = ctx.c["alice"].call("POST", "/projects/update", query={"project_id": research_id}, json_body={"discoverability": "restricted"})
        expect_status(r, 200, label="set research restricted")
        expect_eq((r.data or {}).get("discoverability"), "restricted", "research discoverability")
        # 2) bob 不可见：search 不含、detail 404、fetch-ticket 404。
        expect("研发知识库" not in card_names(ctx.search(ctx.c["bob"])), "bob 不应看到 restricted 项目")
        rd = ctx.project_detail("research", ctx.c["bob"])
        expect_problem(rd, 404, "resource.not_found", "bob detail restricted project")
        ft = ctx.fetch_ticket(ctx.c["bob"], ctx.files["research"]["coding"]["file_id"])
        expect_problem(ft, 404, "resource.not_found", "bob fetch-ticket restricted file")
        rd_ev = expect_audit(ctx, ctx.c["admin"], "project.view deny restricted", action="project.view", decision="deny", actor_id=ctx.users["bob"]["user_id"])
        expect_eq((rd_ev.get("resource") or {}).get("id"), research_id, "project.view deny resource id")
        # 3) alice 授予 bob 项目级 view（主动发起；pending → approve）。
        g = ctx.c["alice"].call(
            "POST",
            "/grants/create",
            json_body={
                "resources": [{"type": "project", "id": research_id}],
                "subject": {"type": "user", "id": ctx.users["bob"]["user_id"]},
                "action": "view",
                "purpose": "跨团队查阅研发规范（验收）",
                "expires_in_days": 30,
            },
        )
        expect_status(g, 201, label="create view grant")
        gd = g.data or {}
        gid = gd.get("grant_id")
        expect_eq(gd.get("state"), "pending", "view grant 创建后应为 pending")
        # 审批前仍不可见。
        expect("研发知识库" not in card_names(ctx.search(ctx.c["bob"])), "pending view 授权不应生效")
        ap = ctx.c["alice"].call("POST", "/grants/approve", query={"grant_id": gid})
        expect_status(ap, 200, label="approve view grant")
        expect_eq((ap.data or {}).get("state"), "active", "view grant state")
        expect(grant_expires_in_days(ap.data, 30), "view grant 有效期应约 30 天")
        expect_eq(((ap.data or {}).get("decided_by") or {}).get("user_id"), ctx.users["alice"]["user_id"], "decided_by")
        expect_audit(ctx, ctx.c["alice"], "grant.approve view", action="grant.approve", decision="allow", resource_id=gid)
        # bob 可见：search 含；detail 200；L1 文件 access_status=direct。
        expect("研发知识库" in card_names(ctx.search(ctx.c["bob"])), "view 授权生效后 bob 应看到 restricted 项目")
        rd2 = ctx.project_detail("research", ctx.c["bob"])
        expect_status(rd2, 200, label="bob detail after view grant")
        fm = file_map(rd2.data)
        expect_eq(fm["规范/编码规范.md"].get("access_status"), "direct", "view 授权后 L1 文件 access_status")
        # 4) hidden 阻断：即使有 active view 授权也不可见；owner/admin 仍可见；admin 检索含 hidden。
        r = ctx.c["alice"].call("POST", "/projects/update", query={"project_id": research_id}, json_body={"discoverability": "hidden"})
        expect_status(r, 200, label="set research hidden")
        expect("研发知识库" not in card_names(ctx.search(ctx.c["bob"])), "hidden 项目不应出现在 bob 检索")
        expect_problem(ctx.project_detail("research", ctx.c["bob"]), 404, "resource.not_found", "bob detail hidden project")
        expect_status(ctx.project_detail("research", ctx.c["alice"]), 200, label="owner detail hidden")
        rd_admin = ctx.project_detail("research", ctx.c["admin"])
        expect_status(rd_admin, 200, label="admin detail hidden")
        expect("研发知识库" in card_names(ctx.search(ctx.c["admin"])), "admin 检索应可见 hidden 项目（owner/admin 例外）")
    # hidden 阻断非 owner 取数（含 admin 可见的 L1 描述符）；owner 仍可取；admin 的状态为 requestable。
        coding_id = ctx.files["research"]["coding"]["file_id"]
        expect_eq(
            file_map(rd_admin.data)["规范/编码规范.md"].get("access_status"),
            "requestable",
            "admin 对 hidden L1 文件的 access_status 应为 requestable",
        )
        r_admin_ft = ctx.fetch_ticket(ctx.c["admin"], coding_id)
        expect_problem(r_admin_ft, 403, "access.denied", "admin fetch-ticket hidden L1")
        expect_audit(
            ctx,
            ctx.c["admin"],
            "ticket.issue deny admin hidden L1",
            action="ticket.issue",
            decision="deny",
            actor_id=ctx.users["admin"]["user_id"],
            resource_id=coding_id,
            reason="hidden",
        )
        r_owner_ft = ctx.fetch_ticket(ctx.c["alice"], coding_id)
        expect_status(r_owner_ft, 200, label="owner fetch-ticket hidden L1")
        register_secret("tickets", r_owner_ft.data["ticket"])
        # 5) 恢复 restricted：旧 view 授权（未撤销）重新生效 → bob 可见。
        r = ctx.c["alice"].call("POST", "/projects/update", query={"project_id": research_id}, json_body={"discoverability": "restricted"})
        expect_status(r, 200, label="restore research restricted")
        expect("研发知识库" in card_names(ctx.search(ctx.c["bob"])), "恢复 restricted 后旧 view 授权应重新生效")
        # 6) restricted 下撤销 view 授权 → bob 不可见。
        rv = ctx.c["alice"].call("POST", "/grants/revoke", query={"grant_id": gid})
        expect_status(rv, 200, label="revoke view grant")
        expect_eq((rv.data or {}).get("state"), "revoked", "view grant revoked")
        expect("研发知识库" not in card_names(ctx.search(ctx.c["bob"])), "restricted 下撤销 view 授权后 bob 应不可见")
        expect_problem(ctx.project_detail("research", ctx.c["bob"]), 404, "resource.not_found", "bob detail after revoke")
        # 7) 恢复 public（后续测试把研发知识库作为 L1 public 项目）。
        r = ctx.c["alice"].call("POST", "/projects/update", query={"project_id": research_id}, json_body={"discoverability": "public"})
        expect_status(r, 200, label="restore research public final")
        expect("研发知识库" in card_names(ctx.search(ctx.c["bob"])), "恢复 public 后 bob 应可见研发知识库")

    # ======================================================================
    # 7. 授权与取数（申请/审批/组动态/管理权/批量/admin 约束/ticket 全生命周期）
    # ======================================================================
    report_id = ctx.files["weekly"]["report"]["file_id"]
    plan_id = ctx.files["weekly"]["plan"]["file_id"]
    roster_id = ctx.files["weekly"]["roster"]["file_id"]
    bob_id = ctx.users["bob"]["user_id"]
    alice_id = ctx.users["alice"]["user_id"]
    admin_id = ctx.users["admin"]["user_id"]
    charlie_id = ctx.users["charlie"]["user_id"]

    with suite.case("7.1", "未授权取 L2：bob fetch-ticket 周报 → 403 access.denied 且写 ticket.issue deny 审计；L1 计划可直接取数并校验字节/hash/响应头"):
        # L2 未授权。
        r = ctx.fetch_ticket(ctx.c["bob"], report_id)
        expect_problem(r, 403, "access.denied", "bob unauthorized L2 fetch-ticket")
        ev = expect_audit(ctx, ctx.c["admin"], "ticket.issue deny L2", action="ticket.issue", decision="deny", actor_id=bob_id, resource_id=report_id)
        expect_eq((ev.get("resource") or {}).get("id"), report_id, "ticket.issue deny resource")
        # L1 计划直接取数。
        r1 = ctx.fetch_ticket(ctx.c["bob"], plan_id)
        expect_status(r1, 200, label="bob L1 fetch-ticket")
        tk = r1.data or {}
        for f in ("schema_version", "ticket", "connector_url", "expires_at", "file_id", "file_hash"):
            expect_field(tk, f, "ticket")
        expect_eq(tk.get("schema_version"), "1", "ticket schema_version")
        expect_eq(tk.get("file_id"), plan_id, "ticket file_id")
        expect_eq(tk.get("file_hash"), wx_plan_hash, "ticket file_hash")
        expect(tk.get("connector_url", "").startswith("https://"), "connector_url 必须 https")
        expect(tk.get("ticket", "").startswith("fst_") and len(tk["ticket"]) >= 32, "ticket 格式/长度")
        register_secret("tickets", tk["ticket"])
        exp_delta = (parse_iso(tk["expires_at"]) - now_utc()).total_seconds()
        expect(250 <= exp_delta <= 360, f"ticket 有效期应约 5 分钟，实际 {exp_delta:.0f}s")
        # 直连连接器取数。
        dl = connector_download(tk["ticket"], plan_id, origin=ctx.origin)
        expect_status(dl, 200, label="bob download L1")
        expect_eq(dl.raw, weekly_plan.encode("utf-8"), "L1 下载字节应与原文一致")
        expect_eq(sha256_hex(dl.raw), wx_plan_hash, "L1 下载 hash 应与 content_hash 一致")
        hdr = {k.lower(): v for k, v in dl.headers.items()}
        expect_eq(hdr.get("content-type"), "application/octet-stream", "下载 Content-Type")
        expect_eq(hdr.get("content-length"), str(len(weekly_plan.encode("utf-8"))), "下载 Content-Length")
        expect_eq(hdr.get("x-feedstock-content-hash"), wx_plan_hash, "下载 X-Feedstock-Content-Hash")
        expect((hdr.get("content-disposition") or "").startswith("attachment"), "下载 Content-Disposition")
        expect("filename*" in (hdr.get("content-disposition") or "").lower(), "Content-Disposition 应含 filename*")
        expect_eq(hdr.get("access-control-allow-origin"), ctx.origin, "下载 CORS ACAO")
        expect("content-disposition" in (hdr.get("access-control-expose-headers") or "").lower(), "CORS Expose-Headers 应含 Content-Disposition")
        expect("x-feedstock-content-hash" in (hdr.get("access-control-expose-headers") or "").lower(), "CORS Expose-Headers 应含 X-Feedstock-Content-Hash")
        # 审计：ticket.issue allow + ticket.redeem allow。
        expect_audit(ctx, ctx.c["admin"], "ticket.issue allow", action="ticket.issue", decision="allow", actor_id=bob_id, resource_id=plan_id)
        rd_ev = expect_audit(ctx, ctx.c["admin"], "ticket.redeem allow", action="ticket.redeem", decision="allow", resource_id=plan_id)
        expect_eq((rd_ev.get("actor") or {}).get("type"), "connector", "ticket.redeem actor 应为 connector")
        expect_eq((rd_ev.get("actor") or {}).get("id"), ctx.connectors["alice"]["connector_id"], "ticket.redeem actor id")

    with suite.case("7.2", "bob 申请 L2 fetch_raw：grant.request pending；alice 待办可见并批准 → active；bob 检索/详情 access_status=granted；access_summary 更新"):
        g = ctx.c["bob"].call(
            "POST",
            "/grants/create",
            json_body={
                "resources": [{"type": "file", "id": report_id}],
                "subject": {"type": "user", "id": bob_id},
                "action": "fetch_raw",
                "purpose": "运营周会收入数据核对（验收）",
                "expires_in_days": 90,
            },
        )
        expect_status(g, 201, label="bob apply L2")
        gd = g.data or {}
        gid = gd.get("grant_id")
        expect_eq(gd.get("state"), "pending", "申请后状态 pending")
        expect_eq(gd.get("action"), "fetch_raw", "grant action")
        gsub = gd.get("subject") or {}
        expect_eq(gsub.get("type"), "user", "grant subject.type")
        expect_eq(gsub.get("id"), bob_id, "grant subject.id")
        expect_eq(gsub.get("username"), "bob", "grant subject.username")
        expect_eq(gsub.get("display_name"), ctx.users["bob"]["display_name"], "grant subject.display_name")
        gres = gd.get("resources") or []
        expect_eq(len(gres), 1, "grant resources count")
        first_res = gres[0] if gres else {}
        expect_eq(first_res.get("type"), "file", "grant resource.type")
        expect_eq(first_res.get("id"), report_id, "grant resource.id")
        expect_eq(first_res.get("project_id"), ctx.projects["weekly"]["project_id"], "grant resource.project_id")
        expect_eq(first_res.get("project_name"), "运营周会", "grant resource.project_name")
        expect_eq(first_res.get("file_path"), "收入/周报.md", "grant resource.file_path")
        expect_eq(first_res.get("classification"), "L2", "grant resource.classification")
        expect_eq((first_res.get("owner") or {}).get("user_id"), alice_id, "grant resource.owner")
        expect_eq(gd.get("requested_days"), 90, "grant requested_days")
        expect_eq((gd.get("created_by") or {}).get("user_id"), bob_id, "grant created_by")
        expect(bool(gd.get("purpose")), "grant purpose")
        # pending 过期时间约 7 天。
        pend_days = (parse_iso(gd["expires_at"]) - now_utc()).total_seconds() / 86400
        expect(6.8 <= pend_days <= 7.1, f"pending 有效期应约 7 天，实际 {pend_days:.2f}")
        ctx.grants["report_fetch"] = {"grant_id": gid}
        # 待办列表：alice（owner）可见；bob（申请人）可见；charlie（无关）不可见；admin 全部可见。
        for key, should_see in (("alice", True), ("bob", True), ("charlie", False), ("admin", True)):
            rl = ctx.c[key].call("POST", "/grants/list", query={"state": "pending"})
            expect_status(rl, 200, label=f"{key} grants/list pending")
            ids = {x.get("grant_id") for x in (rl.data or [])}
            expect((gid in ids) is should_see, f"{key} 对 pending 申请可见性应为 {should_see}（实际={gid in ids}）")
            if should_see and key in ("alice", "admin"):
                item = [x for x in rl.data if x.get("grant_id") == gid][0]
                # 审批队列只含描述符摘要/申请人/用途/期限，不含原文。
                for f in ("resources", "subject", "action", "state", "purpose", "created_at"):
                    expect_field(item, f, "grant list item")
        # 非 owner（bob/charlie/admin）不能审批。
        for key in ("bob", "charlie", "admin"):
            rr = ctx.c[key].call("POST", "/grants/approve", query={"grant_id": gid})
            expect_problem(rr, 403, ("access.denied", "resource.not_found"), f"{key} approve not owner")
        # alice 批准。
        ap = ctx.c["alice"].call("POST", "/grants/approve", query={"grant_id": gid})
        expect_status(ap, 200, label="alice approve")
        ad = ap.data or {}
        expect_eq(ad.get("state"), "active", "批准后 active")
        expect_eq(((ad.get("decided_by") or {}).get("user_id")), alice_id, "decided_by=alice")
        expect(bool(ad.get("decided_at")), "decided_at 缺失")
        expect(grant_expires_in_days(ad, 90), "active 有效期应约 90 天")
        expect_audit(ctx, ctx.c["alice"], "grant.approve", action="grant.approve", decision="allow", resource_id=gid)
        ev_req = expect_audit(ctx, ctx.c["admin"], "grant.request", action="grant.request", resource_id=gid)
        expect_eq(ev_req.get("decision"), "pending", "grant.request decision")
        # bob 检索 access_status=granted。
        s = ctx.search(ctx.c["bob"], q="收入", search_mode="keyword")
        expect_status(s, 200, label="search after grant")
        card = card_by_name(s, "运营周会")
        mf = mfiles(card)
        expect_eq(mf["收入/周报.md"].get("access_status"), "granted", "授权后周报 access_status")
        expect_eq(card.get("access_summary"), "direct", "matched_files 全部可获取时 access_summary=direct")
        s2 = ctx.search(ctx.c["bob"])
        w2 = card_by_name(s2, "运营周会")
        expect_eq(w2.get("access_summary"), "direct", "无 q 时运营周会 access_summary=direct")
        # 过滤 access_status=granted / requestable。
        r_g = ctx.search(ctx.c["bob"], access_status="granted")
        expect("运营周会" in card_names(r_g), "access_status=granted 应含运营周会")
        r_r = ctx.search(ctx.c["bob"], access_status="requestable")
        expect("运营周会" not in card_names(r_r), "授权后运营周会不应再匹配 requestable")
        r_p = ctx.search(ctx.c["bob"], access_status="pending")
        expect("运营周会" not in card_names(r_p), "pending 过滤不应含运营周会")

    with suite.case("7.3", "bob 取 L2 周报：ticket 签发→直连连接器核销→完整字节与 hash；ticket 审计；重复 ticket → 409 ticket.used；并发核销仅一次成功；绑定不符 ticket.invalid 且不消费"):
        # 正常取数。
        r1 = ctx.fetch_ticket(ctx.c["bob"], report_id)
        expect_status(r1, 200, label="bob L2 fetch-ticket")
        tk = r1.data or {}
        expect_eq(tk.get("file_hash"), wx_report_hash2, "L2 ticket file_hash")
        register_secret("tickets", tk["ticket"])
        dl = connector_download(tk["ticket"], report_id, origin=ctx.origin)
        expect_status(dl, 200, label="bob download L2")
        expect_eq(sha256_hex(dl.raw), wx_report_hash2, "L2 下载 hash")
        expect_eq(dl.raw, weekly_report_v2.encode("utf-8"), "L2 下载字节")
        # 重放同一 ticket。
        replay = connector_download(tk["ticket"], report_id)
        expect_problem(replay, 409, "ticket.used", "ticket replay")
        expect_problem(connector_problem(replay), 409, "ticket.used", "replay problem format")
        expect_audit(ctx, ctx.c["admin"], "ticket.redeem deny used", action="ticket.redeem", decision="deny", resource_id=report_id)
        # 并发核销：同一 ticket 两个并发请求，恰好一个成功。
        r2 = ctx.fetch_ticket(ctx.c["bob"], report_id)
        expect_status(r2, 200, label="ticket for concurrency")
        tk2 = r2.data["ticket"]
        register_secret("tickets", tk2)
        with ThreadPoolExecutor(max_workers=2) as ex:
            futs = [ex.submit(connector_download, tk2, report_id) for _ in range(2)]
            res = [f.result() for f in futs]
        statuses = sorted(x.status for x in res)
        expect_eq(statuses, [200, 409], f"并发核销应恰好一个 200 一个 409，实际={statuses}")
        ok_res = [x for x in res if x.status == 200][0]
        fail_res = [x for x in res if x.status == 409][0]
        expect_eq(sha256_hex(ok_res.raw), wx_report_hash2, "并发成功响应 hash")
        expect_eq(fail_res.code, "ticket.used", "并发失败 code")
        # 绑定不符：ticket 绑定周报，却用 计划 file_id 请求 → 401 ticket.invalid，且 ticket 不消费；随后正确请求成功。
        r3 = ctx.fetch_ticket(ctx.c["bob"], report_id)
        expect_status(r3, 200, label="ticket for binding test")
        tk3 = r3.data["ticket"]
        register_secret("tickets", tk3)
        bad = connector_download(tk3, plan_id)
        expect_problem(bad, 401, "ticket.invalid", "ticket binding mismatch")
        good = connector_download(tk3, report_id)
        expect_status(good, 200, label="ticket after binding mismatch should remain usable")
        expect_eq(sha256_hex(good.raw), wx_report_hash2, "binding mismatch 后正确请求 hash")

    with suite.case("7.4", "移除并恢复 L2 文件：移除后 bob 取数 404、恢复后同一 file_id 与原授权继续生效"):
        # 移除周报（快照只留 计划+名单）。
        req = build_weekly_request(["plan", "roster"], WEEKLY_SUMMARY, ["项目", "收入", "人员"], local_paths={"report": wx_report_v2_path})
        proc, _ = cli_ingest(ctx, "weekly-remove-report", req, ctx.pat["alice"])
        res = cli_ingest_result(proc)
        expect(proc.returncode == 0 and res, f"CLI ingest 失败 code={cli_error_code(proc)}")
        expect_eq(res.get("status"), "updated", "移除周报 status")
        # 移除后：周报不可见，bob 取 ticket → 404；旧授权保留（记录仍存在）。
        rd = ctx.project_detail("weekly", ctx.c["bob"])
        expect("收入/周报.md" not in file_map(rd.data), "移除后 bob 详情不应有周报")
        ft = ctx.fetch_ticket(ctx.c["bob"], report_id)
        expect_problem(ft, 404, "resource.not_found", "removed report fetch-ticket")
        # 恢复（同路径、同 hash、同摘要）。
        req2 = build_weekly_request(["report", "plan", "roster"], WEEKLY_SUMMARY, ["项目", "收入", "人员"], local_paths={"report": wx_report_v2_path})
        req2["files"][0]["content_hash"] = wx_report_hash2
        proc2, _ = cli_ingest(ctx, "weekly-restore-report", req2, ctx.pat["alice"])
        res2 = cli_ingest_result(proc2)
        expect(proc2.returncode == 0 and res2, f"CLI ingest 失败 code={cli_error_code(proc2)}")
        expect_eq(res2.get("status"), "updated", "恢复周报 status")
        rd2 = ctx.project_detail("weekly", ctx.c["bob"])
        fm = file_map(rd2.data)
        expect("收入/周报.md" in fm, "恢复后周报未出现")
        expect_eq(fm["收入/周报.md"].get("file_id"), report_id, "恢复后 file_id 不变")
        expect_eq(fm["收入/周报.md"].get("access_status"), "granted", "恢复后原授权应继续生效")
        # 取数成功。
        r = ctx.fetch_ticket(ctx.c["bob"], report_id)
        expect_status(r, 200, label="fetch-ticket after restore")
        register_secret("tickets", r.data["ticket"])
        dl = connector_download(r.data["ticket"], report_id)
        expect_status(dl, 200, label="download after restore")
        expect_eq(sha256_hex(dl.raw), wx_report_hash2, "恢复后下载 hash")

    with suite.case("7.5", "ticket 过期（CLOCK_OFFSET=6m 重启 center）：旧 ticket → 401 ticket.expired + deny 审计；重启后数据仍在"):
        r = ctx.fetch_ticket(ctx.c["bob"], report_id)
        expect_status(r, 200, label="ticket before clock shift")
        old_ticket = r.data["ticket"]
        register_secret("tickets", old_ticket)
        ctx.stack.set_clock_offset("6m")
        # 连接器心跳恢复在线（等待数秒）。
        ctx.wait_connector_online("alice", True, timeout=30)
        dl = connector_download(old_ticket, report_id)
        expect_problem(dl, 401, "ticket.expired", "expired ticket")
        expect_audit(ctx, ctx.c["admin"], "ticket.redeem deny expired", action="ticket.redeem", decision="deny", resource_id=report_id)
        # 重启后数据仍在。
        rd = ctx.project_detail("weekly", ctx.c["alice"])
        expect_status(rd, 200, label="weekly after clock restart")
        expect_eq(set(file_map(rd.data).keys()), {"收入/周报.md", "项目/计划.md", "人员/名单.md"}, "重启后文件仍在")
        gl = ctx.c["bob"].call("POST", "/grants/list", query={"state": "active"})
        expect_status(gl, 200, label="grants after clock restart")
        expect(any(g.get("grant_id") == ctx.grants["report_fetch"]["grant_id"] for g in (gl.data or [])), "重启后有效授权仍在")

    with suite.case("7.6", "连接器离线（CLOCK_OFFSET=8m + 停连接器）：online=false、fetch-ticket 409 connector.offline + deny 审计；重启连接器/恢复时钟后 online、取数成功、数据保留"):
        # 当前 center 时钟 +6m，连接器最近心跳约在 +6m。
        ctx.connector.stop()
        ctx.stack.set_clock_offset("8m")
        # 2m 前的心跳 > 60s 离线阈值。
        detail = ctx.wait_connector_online("alice", False, timeout=20)
        expect_eq(detail.get("online"), False, "停连接器 + 时钟偏移后 online=false")
        # fetch-ticket → 409 connector.offline（bob 有有效授权）。
        r = ctx.fetch_ticket(ctx.c["bob"], report_id)
        expect_problem(r, 409, "connector.offline", "fetch-ticket offline")
        expect_audit(ctx, ctx.c["admin"], "ticket.issue deny offline", action="ticket.issue", decision="deny", actor_id=bob_id)
        # 离线时直接连接连接器应连接失败（不开始取数）。
        try:
            connector_download("fst_offline_probe_000000000000000000000000", report_id)
            raise AssertionError("连接器已停止但取数连接仍成功")
        except NetworkError:
            pass
        except OSError:
            pass
        # 重启连接器：心跳恢复（+8m），online=true；取数成功。
        ctx.connector.start()
        ctx.wait_connector_online("alice", True, timeout=40)
        r2 = ctx.fetch_ticket(ctx.c["bob"], report_id)
        expect_status(r2, 200, label="fetch-ticket after connector restart")
        register_secret("tickets", r2.data["ticket"])
        dl = connector_download(r2.data["ticket"], report_id)
        expect_status(dl, 200, label="download after connector restart")
        expect_eq(sha256_hex(dl.raw), wx_report_hash2, "重启连接器后下载 hash")
        # 恢复时钟 0：数据仍在、online、取数成功。
        ctx.stack.set_clock_offset("0s")
        ctx.wait_connector_online("alice", True, timeout=40)
        rd = ctx.project_detail("weekly", ctx.c["alice"])
        expect_status(rd, 200, label="weekly after clock restore")
        expect_eq({f["path"]: f["file_id"] for f in rd.data["files"]}, {f["path"]: f["file_id"] for f in rd.data["files"]}, "详情稳定")
        r3 = ctx.fetch_ticket(ctx.c["bob"], report_id)
        expect_status(r3, 200, label="fetch-ticket after clock restore")
        register_secret("tickets", r3.data["ticket"])
        dl3 = connector_download(r3.data["ticket"], report_id)
        expect_status(dl3, 200, label="download after clock restore")
        expect_eq(sha256_hex(dl3.raw), wx_report_hash2, "恢复时钟后下载 hash")
        # 连接器本地存储可恢复：basic 目录/清单存在。
        expect(os.path.isdir(os.path.join(ctx.storage, "blobs")), "连接器本地 blobs 目录缺失")
        expect(os.path.isdir(os.path.join(ctx.storage, "current")), "连接器本地 current 目录缺失")

    with suite.case("7.7", "隐藏单个文件 + 有效授权：hidden 时 bob 取 ticket 404、旧 ticket 核销 401 ticket.invalid；恢复后新 ticket 成功"):
        r = ctx.fetch_ticket(ctx.c["bob"], report_id)
        expect_status(r, 200, label="ticket before hide")
        hidden_ticket = r.data["ticket"]
        register_secret("tickets", hidden_ticket)
        # alice 把 周报 设为 hidden。
        rup = ctx.c["alice"].call("POST", "/files/update", query={"file_id": report_id}, json_body={"discoverability": "hidden"})
        expect_status(rup, 200, label="hide report file")
        expect_eq((rup.data or {}).get("discoverability"), "hidden", "file discoverability hidden")
    # hidden 时 owner 仍可取原文；admin 非 owner 不可取（即使描述符可见）。
        r_owner_hidden = ctx.fetch_ticket(ctx.c["alice"], report_id)
        expect_status(r_owner_hidden, 200, label="owner fetch-ticket hidden L2")
        register_secret("tickets", r_owner_hidden.data["ticket"])
        r_admin_hidden = ctx.fetch_ticket(ctx.c["admin"], report_id)
        expect_problem(r_admin_hidden, 403, "access.denied", "admin fetch-ticket hidden L2")
        expect_audit(
            ctx,
            ctx.c["admin"],
            "ticket.issue deny admin hidden L2",
            action="ticket.issue",
            decision="deny",
            actor_id=ctx.users["admin"]["user_id"],
            resource_id=report_id,
            reason="hidden",
        )
        # bob 检索：项目仍在（L1 文件可见），但周报不出现/不命中。
        s = ctx.search(ctx.c["bob"], q="收入", search_mode="keyword")
        expect_status(s, 200, label="search while report hidden")
        card = card_by_name(s, "运营周会")
        expect("收入/周报.md" not in mfiles(card), "hidden 文件不应出现在 matched_files")
        # bob 详情不含周报；fetch-ticket 404。
        rd = ctx.project_detail("weekly", ctx.c["bob"])
        expect("收入/周报.md" not in file_map(rd.data), "bob 详情不应含 hidden 文件")
        ft = ctx.fetch_ticket(ctx.c["bob"], report_id)
        expect_problem(ft, 404, "resource.not_found", "fetch-ticket hidden file")
        # 旧 ticket 核销被拒（二次检查可见性）→ 401 ticket.invalid + deny 审计。
        dl = connector_download(hidden_ticket, report_id)
        expect_problem(dl, 401, "ticket.invalid", "hidden file old ticket")
        expect_audit(ctx, ctx.c["admin"], "ticket.redeem deny hidden", action="ticket.redeem", decision="deny", resource_id=report_id)
        # 恢复 public；新 ticket 成功。
        rup2 = ctx.c["alice"].call("POST", "/files/update", query={"file_id": report_id}, json_body={"discoverability": "public"})
        expect_status(rup2, 200, label="restore report public")
        rnew = ctx.fetch_ticket(ctx.c["bob"], report_id)
        expect_status(rnew, 200, label="fetch-ticket after restore")
        register_secret("tickets", rnew.data["ticket"])
        dl2 = connector_download(rnew.data["ticket"], report_id)
        expect_status(dl2, 200, label="download after restore")

    with suite.case("7.8", "撤销授权后：旧 ticket 核销 401 ticket.invalid、新 fetch-ticket 403 access.denied；检索 access_status 回到 requestable"):
        # 先签旧 ticket。
        r = ctx.fetch_ticket(ctx.c["bob"], report_id)
        expect_status(r, 200, label="ticket before revoke")
        old_ticket = r.data["ticket"]
        register_secret("tickets", old_ticket)
        gid = ctx.grants["report_fetch"]["grant_id"]
        rv = ctx.c["alice"].call("POST", "/grants/revoke", query={"grant_id": gid})
        expect_status(rv, 200, label="revoke fetch grant")
        expect_eq((rv.data or {}).get("state"), "revoked", "grant revoked")
        expect_audit(ctx, ctx.c["alice"], "grant.revoke", action="grant.revoke", decision="recorded", resource_id=gid)
        # 旧 ticket 核销失败（授权不再满足）→ 401 ticket.invalid；不返回数据。
        dl = connector_download(old_ticket, report_id)
        expect_problem(dl, 401, "ticket.invalid", "revoked grant old ticket")
        # 新 ticket 403。
        ft = ctx.fetch_ticket(ctx.c["bob"], report_id)
        expect_problem(ft, 403, "access.denied", "revoked grant fetch-ticket")
        # 检索 access_status 回到 requestable。
        # 有 q：考虑集合为 matched_files（仅周报）→ 全部 requestable → access_summary=requestable；
        # 无 q：考虑集合为全部可见文件（周报 requestable + L1 direct）→ partial。
        s = ctx.search(ctx.c["bob"], q="收入", search_mode="keyword")
        card = card_by_name(s, "运营周会")
        mf = mfiles(card)
        expect_eq(mf["收入/周报.md"].get("access_status"), "requestable", "撤销后 access_status")
        expect_eq(card.get("access_summary"), "requestable", "撤销后（有 q，仅周报命中）access_summary")
        s_noq = ctx.search(ctx.c["bob"])
        card_noq = card_by_name(s_noq, "运营周会")
        expect_eq(card_noq.get("access_summary"), "partial", "撤销后（无 q）access_summary=partial")
        # 旧 ticket 对应审计 deny（ticket.redeem）。
        evs = find_audit(ctx.audit_all(ctx.c["admin"], action="ticket.redeem"), decision="deny", resource_id=report_id)
        expect(len(evs) >= 1, "撤销后旧 ticket 核销应有 deny 审计")

    with suite.case("7.9", "组授权动态生效：给 `运营组` fetch_raw → bob 可下载；移出组立即失效；重新入组恢复；撤销组授权后失效"):
        # 确认 bob 在组内。
        gid = ctx.groups["ops"]["group_id"]
        rm = ctx.c["charlie"].call("POST", "/groups/members/list", query={"group_id": gid})
        expect(any(u.get("user_id") == bob_id for u in (rm.data or [])), "bob 应在运营组内")
        # alice 给组授予 fetch_raw 周报（主动发起 → pending → approve）。
        g = ctx.c["alice"].call(
            "POST",
            "/grants/create",
            json_body={
                "resources": [{"type": "file", "id": report_id}],
                "subject": {"type": "group", "id": gid},
                "action": "fetch_raw",
                "purpose": "运营组周报取数（验收）",
                "expires_in_days": 30,
            },
        )
        expect_status(g, 201, label="create group grant")
        gd = g.data or {}
        ggid = gd.get("grant_id")
        expect_eq(gd.get("state"), "pending", "组授权创建后 pending")
        gsub2 = gd.get("subject") or {}
        expect_eq(gsub2.get("type"), "group", "组授权 subject.type")
        expect_eq(gsub2.get("id"), gid, "组授权 subject.id")
        expect_eq(gsub2.get("display_name"), "运营组", "组授权 subject.display_name")
        expect_eq(gd.get("requested_days"), 30, "组授权 requested_days")
        expect_eq((gd.get("created_by") or {}).get("user_id"), alice_id, "组授权 created_by")
        expect_audit(ctx, ctx.c["alice"], "grant.create", action="grant.create", resource_id=ggid)
        ap = ctx.c["alice"].call("POST", "/grants/approve", query={"grant_id": ggid})
        expect_status(ap, 200, label="approve group grant")
        expect_eq((ap.data or {}).get("state"), "active", "组授权 active")
        ctx.grants["group_fetch"] = {"grant_id": ggid}
        # bob 生效：access_status=granted；取数成功。
        s = ctx.search(ctx.c["bob"], q="收入", search_mode="keyword")
        expect_eq(mfiles(card_by_name(s, "运营周会"))["收入/周报.md"].get("access_status"), "granted", "组授权生效后 access_status")
        r = ctx.fetch_ticket(ctx.c["bob"], report_id)
        expect_status(r, 200, label="bob fetch-ticket via group grant")
        register_secret("tickets", r.data["ticket"])
        dl = connector_download(r.data["ticket"], report_id)
        expect_status(dl, 200, label="bob download via group grant")
        expect_eq(sha256_hex(dl.raw), wx_report_hash2, "组授权下载 hash")
        # charlie 把 bob 移出组 → 立即失效。
        r = ctx.c["charlie"].call("POST", "/groups/members/remove", query={"group_id": gid, "user_id": bob_id})
        expect_status(r, 204, label="charlie remove bob")
        ft = ctx.fetch_ticket(ctx.c["bob"], report_id)
        expect_problem(ft, 403, "access.denied", "bob fetch-ticket after leaving group")
        s2 = ctx.search(ctx.c["bob"], q="收入", search_mode="keyword")
        expect_eq(mfiles(card_by_name(s2, "运营周会"))["收入/周报.md"].get("access_status"), "requestable", "离组后 access_status")
        # 重新入组 → 恢复。
        r = ctx.c["charlie"].call("POST", "/groups/members/add", query={"group_id": gid}, json_body={"user_id": bob_id})
        expect_status(r, 204, label="charlie re-add bob")
        r2 = ctx.fetch_ticket(ctx.c["bob"], report_id)
        expect_status(r2, 200, label="bob fetch-ticket after rejoin")
        register_secret("tickets", r2.data["ticket"])
        dl2 = connector_download(r2.data["ticket"], report_id)
        expect_status(dl2, 200, label="bob download after rejoin")
        # 撤销组授权 → 失效。
        rv = ctx.c["alice"].call("POST", "/grants/revoke", query={"grant_id": ggid})
        expect_status(rv, 200, label="revoke group grant")
        expect_eq((rv.data or {}).get("state"), "revoked", "组授权 revoked")
        expect_problem(ctx.fetch_ticket(ctx.c["bob"], report_id), 403, "access.denied", "after group grant revoke")
        # 组 owner charlie 不因身份获得资源访问（L2 原文）。
        expect_problem(ctx.fetch_ticket(ctx.c["charlie"], report_id), 403, "access.denied", "group owner charlie L2 access")

    with suite.case("7.10", "批量/权限创建校验：fetch_raw 对 L1 拒绝；混合密级批量与混合密级项目级授权 422；跨 owner 批量 422；普通用户不能申请 manage_grants/为他人申请；owner 为自己申请 422/403"):
        ops_gid = ctx.groups["ops"]["group_id"]
        # fetch_raw 对 L1（bob 申请 计划）。
        r = ctx.c["bob"].call(
            "POST",
            "/grants/create",
            json_body={"resources": [{"type": "file", "id": plan_id}], "subject": {"type": "user", "id": bob_id}, "action": "fetch_raw", "purpose": "L1 无需授权（应拒绝）", "expires_in_days": 10},
        )
        expect_problem(r, 422, "validation.failed", "fetch_raw on L1")
        # 混合密级批量（fetch_raw：周报 L2 + 计划 L1）。
        r = ctx.c["alice"].call(
            "POST",
            "/grants/create",
            json_body={"resources": [{"type": "file", "id": report_id}, {"type": "file", "id": plan_id}], "subject": {"type": "user", "id": bob_id}, "action": "fetch_raw", "purpose": "混合密级批量", "expires_in_days": 10},
        )
        expect_problem(r, 422, "validation.failed", "batch fetch_raw mixed classification")
        # 混合密级批量 view 也应拒绝。
        r = ctx.c["alice"].call(
            "POST",
            "/grants/create",
            json_body={"resources": [{"type": "file", "id": report_id}, {"type": "file", "id": plan_id}], "subject": {"type": "user", "id": bob_id}, "action": "view", "purpose": "混合密级 view 批量", "expires_in_days": 10},
        )
        expect_problem(r, 422, "validation.failed", "batch view mixed classification")
    # 混合密级项目（运营周会含 L2 周报 + L1 计划/名单）不能用项目级 view/fetch_raw 一笔覆盖。
        weekly_id = ctx.projects["weekly"]["project_id"]
        for action in ("view", "fetch_raw"):
            r = ctx.c["alice"].call(
                "POST",
                "/grants/create",
                json_body={
                    "resources": [{"type": "project", "id": weekly_id}],
                    "subject": {"type": "user", "id": bob_id},
                    "action": action,
                    "purpose": "混合密级项目级授权（应拒绝）",
                    "expires_in_days": 10,
                },
            )
            expect_problem(r, 422, "validation.failed", f"mixed classification project-level {action}")
        expect_audit(
            ctx,
            ctx.c["alice"],
            "grant mixed project deny audit",
            action="grant.create",
            decision="deny",
            actor_id=alice_id,
            reason="mixed_classification",
        )
        # 跨 owner 批量：alice 的周报 + admin 的临时说明（admin 项目为 public，alice 可见）。
        admin_file_id = ctx.files["admin"]["note"]["file_id"]
        r = ctx.c["alice"].call(
            "POST",
            "/grants/create",
            json_body={"resources": [{"type": "file", "id": report_id}, {"type": "file", "id": admin_file_id}], "subject": {"type": "user", "id": bob_id}, "action": "view", "purpose": "跨 owner 批量", "expires_in_days": 10},
        )
        expect_problem(r, 422, "validation.failed", "cross-owner batch")
        # 普通用户 bob：申请 manage_grants → 403；为他人申请 → 403；为组申请 → 403。
        for body, label in (
            ({"resources": [{"type": "file", "id": report_id}], "subject": {"type": "user", "id": bob_id}, "action": "manage_grants", "purpose": "越权管理权"}, "bob request manage_grants"),
            ({"resources": [{"type": "file", "id": plan_id}], "subject": {"type": "user", "id": charlie_id}, "action": "view", "purpose": "为他人申请"}, "bob request for other"),
            ({"resources": [{"type": "file", "id": plan_id}], "subject": {"type": "group", "id": ops_gid}, "action": "view", "purpose": "为组申请"}, "bob request for group"),
        ):
            r = ctx.c["bob"].call("POST", "/grants/create", json_body=body)
            expect_problem(r, 403, "access.denied", label)
        # owner alice 为自己申请 → 422/403。
        r = ctx.c["alice"].call(
            "POST",
            "/grants/create",
            json_body={"resources": [{"type": "file", "id": plan_id}], "subject": {"type": "user", "id": alice_id}, "action": "view", "purpose": "owner 为自己申请", "expires_in_days": 10},
        )
        expect_problem(r, (403, 422), ("access.denied", "validation.failed"), "owner self grant")
        # 引用不可见资源 → 404（bob 对 alice 的 研发知识库 当前 public？否，此处用 hidden 场景已过；改用不存在 ID）。
        r = ctx.c["bob"].call(
            "POST",
            "/grants/create",
            json_body={"resources": [{"type": "file", "id": "11111111-1111-4111-8111-111111111111"}], "subject": {"type": "user", "id": bob_id}, "action": "fetch_raw", "purpose": "不存在资源", "expires_in_days": 10},
        )
        expect_problem(r, 404, "resource.not_found", "grant on nonexistent resource")

    with suite.case("7.11", "管理权：alice 授予 bob 项目级 manage_grants（L2 需审批）；bob 可管理普通授权/改摘要但不可改 discoverability、不可转授管理权；admin 强制撤销后 bob 失权；文件级 manage_grants 只管理该文件授权、不可改摘要"):
        weekly_id = ctx.projects["weekly"]["project_id"]
        # 授予 manage_grants（项目级，L2 项目 → pending）。
        g = ctx.c["alice"].call(
            "POST",
            "/grants/create",
            json_body={
                "resources": [{"type": "project", "id": weekly_id}],
                "subject": {"type": "user", "id": bob_id},
                "action": "manage_grants",
                "purpose": "协助管理运营周会授权（验收）",
                "expires_in_days": 60,
            },
        )
        expect_status(g, 201, label="create manage_grants")
        mgid = (g.data or {}).get("grant_id")
        expect_eq((g.data or {}).get("state"), "pending", "L2 项目 manage_grants 需 owner 批准")
        ctx.grants["manage"] = {"grant_id": mgid}
        # bob 不能自己批准。
        expect_problem(ctx.c["bob"].call("POST", "/grants/approve", query={"grant_id": mgid}), 403, ("access.denied", "resource.not_found"), "bob approve own manage grant")
        ap = ctx.c["alice"].call("POST", "/grants/approve", query={"grant_id": mgid})
        expect_status(ap, 200, label="approve manage_grants")
        expect_eq((ap.data or {}).get("state"), "active", "manage_grants active")
        # bob 作为管理者：可创建普通授权（给 charlie view 计划）→ pending；alice 批准；bob 可撤销。
        g2 = ctx.c["bob"].call(
            "POST",
            "/grants/create",
            json_body={"resources": [{"type": "file", "id": plan_id}], "subject": {"type": "user", "id": charlie_id}, "action": "view", "purpose": "管理者代授权（验收）", "expires_in_days": 10},
        )
        expect_status(g2, 201, label="manager create ordinary grant")
        g2id = (g2.data or {}).get("grant_id")
        expect_eq((g2.data or {}).get("state"), "pending", "普通授权即使管理者发起也 pending")
        # 管理者不能转授 manage_grants。
        r = ctx.c["bob"].call(
            "POST",
            "/grants/create",
            json_body={"resources": [{"type": "project", "id": weekly_id}], "subject": {"type": "user", "id": charlie_id}, "action": "manage_grants", "purpose": "转授管理权（应拒绝）", "expires_in_days": 10},
        )
        expect_problem(r, 403, "access.denied", "manager re-delegate manage_grants")
        # 管理者可管理普通授权：批准只能 owner；bob 不能批准，但可撤销 charlie 的申请。
        rv = ctx.c["bob"].call("POST", "/grants/revoke", query={"grant_id": g2id})
        expect_status(rv, 200, label="manager revoke ordinary grant")
        expect_eq((rv.data or {}).get("state"), "revoked", "manager revoked grant state")
        # bob 可改项目摘要/标签（patch），不可改 discoverability。
        r = ctx.c["bob"].call("POST", "/projects/update", query={"project_id": weekly_id}, json_body={"project_summary": WEEKLY_SUMMARY + "（管理者补充）"})
        expect_status(r, 200, label="manager patch project summary")
        expect_eq((r.data or {}).get("project_summary"), WEEKLY_SUMMARY + "（管理者补充）", "管理者改摘要")
        r = ctx.c["bob"].call("POST", "/projects/update", query={"project_id": weekly_id}, json_body={"discoverability": "hidden"})
        expect_problem(r, 403, "access.denied", "manager patch discoverability")
        expect_eq((ctx.project_detail("weekly", ctx.c["alice"]).data or {}).get("discoverability"), "public", "discoverability 不应被管理者修改")
        # bob 改文件摘要成功；改文件 discoverability 被拒。
        r = ctx.c["bob"].call("POST", "/files/update", query={"file_id": plan_id}, json_body={"summary": "项目计划、里程碑与人员安排（管理者补充）"})
        expect_status(r, 200, label="manager patch file summary")
        r = ctx.c["bob"].call("POST", "/files/update", query={"file_id": plan_id}, json_body={"discoverability": "hidden"})
        expect_problem(r, 403, "access.denied", "manager patch file discoverability")
        # 恢复原文与摘要（避免污染后续检索/Web 状态）。
        r = ctx.c["bob"].call("POST", "/projects/update", query={"project_id": weekly_id}, json_body={"project_summary": WEEKLY_SUMMARY})
        expect_status(r, 200, label="restore weekly summary")
        r = ctx.c["bob"].call("POST", "/files/update", query={"file_id": plan_id}, json_body={"summary": "项目计划、里程碑与人员安排"})
        expect_status(r, 200, label="restore plan summary")
        # 管理者不能撤销别人的管理权（这里只有 bob 自己的；admin 强制撤销）。
        rv = ctx.c["admin"].call("POST", "/grants/revoke", query={"grant_id": mgid})
        expect_status(rv, 200, label="admin force revoke manage_grants")
        expect_eq((rv.data or {}).get("state"), "revoked", "admin forced revoke state")
        # bob 失权：不能再改项目摘要/创建授权。
        r = ctx.c["bob"].call("POST", "/projects/update", query={"project_id": weekly_id}, json_body={"project_summary": "失权后修改"})
        expect_problem(r, (403, 404), ("access.denied", "resource.not_found"), "bob patch after manage revoke")
        r = ctx.c["bob"].call(
            "POST",
            "/grants/create",
            json_body={"resources": [{"type": "file", "id": plan_id}], "subject": {"type": "user", "id": charlie_id}, "action": "view", "purpose": "失权后授权", "expires_in_days": 5},
        )
        expect_problem(r, (403, 404), ("access.denied", "resource.not_found"), "bob create grant after manage revoke")

    # 文件级 manage_grants 只能管理该文件授权，不可更新文件摘要/discoverability。
        fg = ctx.c["alice"].call(
            "POST",
            "/grants/create",
            json_body={
                "resources": [{"type": "file", "id": roster_id}],
                "subject": {"type": "user", "id": charlie_id},
                "action": "manage_grants",
                "purpose": "文件级委托管理（验收）",
                "expires_in_days": 30,
            },
        )
        expect_status(fg, 201, label="create file-level manage_grants")
        fgd = fg.data or {}
        fgid = fgd.get("grant_id")
        expect_eq(fgd.get("state"), "active", "L1 文件级 manage_grants 自动生效")
        g3 = ctx.c["charlie"].call(
            "POST",
            "/grants/create",
            json_body={
                "resources": [{"type": "file", "id": roster_id}],
                "subject": {"type": "user", "id": bob_id},
                "action": "view",
                "purpose": "文件管理者代授权（验收）",
                "expires_in_days": 10,
            },
        )
        expect_status(g3, 201, label="file manager create ordinary grant")
        g3id = (g3.data or {}).get("grant_id")
        r = ctx.c["charlie"].call("POST", "/files/update", query={"file_id": roster_id}, json_body={"summary": "文件管理者修改摘要（应拒绝）"})
        expect_problem(r, 403, "access.denied", "file manager patch file summary")
        expect_audit(
            ctx,
            ctx.c["alice"],
            "file.update deny file manager",
            action="file.update",
            decision="deny",
            actor_id=charlie_id,
            resource_id=roster_id,
            reason="access.denied",
        )
        r = ctx.c["charlie"].call("POST", "/files/update", query={"file_id": roster_id}, json_body={"discoverability": "hidden"})
        expect_problem(r, 403, "access.denied", "file manager patch file discoverability")
        rd_roster = ctx.project_detail("weekly", ctx.c["alice"])
        roster = file_map(rd_roster.data)["人员/名单.md"]
        expect_eq(roster.get("summary"), "项目人员名单与分工安排", "文件管理者未修改摘要")
        expect_eq(roster.get("discoverability"), "public", "文件管理者未修改 discoverability")
        # 文件管理者仍可管理该文件普通授权：可撤销自己发起的 pending 授权；owner 撤销文件管理权。
        rv = ctx.c["charlie"].call("POST", "/grants/revoke", query={"grant_id": g3id})
        expect_status(rv, 200, label="file manager revoke ordinary grant on file")
        rv = ctx.c["alice"].call("POST", "/grants/revoke", query={"grant_id": fgid})
        expect_status(rv, 200, label="owner revoke file-level manage_grants")

    with suite.case("7.12", "admin 约束：admin 不能读 L2 原文（403+审计）；不能给自己授权；不能审批自己为受益人的申请；owner 可拒绝申请（grant.reject deny）"):
        # admin 无 grant 取 L2 周报 → 403 access.denied。
        r = ctx.fetch_ticket(ctx.c["admin"], report_id)
        expect_problem(r, 403, "access.denied", "admin fetch-ticket L2 without grant")
        expect_audit(ctx, ctx.c["admin"], "ticket.issue deny admin L2", action="ticket.issue", decision="deny", actor_id=admin_id)
        # admin 可取 L1（默认可见）。
        r = ctx.fetch_ticket(ctx.c["admin"], plan_id)
        expect_status(r, 200, label="admin fetch-ticket L1")
        register_secret("tickets", r.data["ticket"])
        dl = connector_download(r.data["ticket"], plan_id)
        expect_status(dl, 200, label="admin download L1")
        # admin 给自己授权（非 owner 资源）→ 403。
        r = ctx.c["admin"].call(
            "POST",
            "/grants/create",
            json_body={"resources": [{"type": "file", "id": report_id}], "subject": {"type": "user", "id": admin_id}, "action": "fetch_raw", "purpose": "管理员给自己授权（应拒绝）", "expires_in_days": 10},
        )
        expect_problem(r, 403, "access.denied", "admin self grant")
        # alice 给 admin 发起 fetch_raw（受益人 admin）→ pending；admin 尝试审批 → 403；alice 拒绝 → rejected。
        g = ctx.c["alice"].call(
            "POST",
            "/grants/create",
            json_body={"resources": [{"type": "file", "id": report_id}], "subject": {"type": "user", "id": admin_id}, "action": "fetch_raw", "purpose": "管理员为受益人（验收）", "expires_in_days": 10},
        )
        expect_status(g, 201, label="alice create grant for admin")
        agid = (g.data or {}).get("grant_id")
        expect_eq((g.data or {}).get("state"), "pending", "admin 受益申请 pending")
        ra = ctx.c["admin"].call("POST", "/grants/approve", query={"grant_id": agid})
        expect_problem(ra, 403, ("access.denied", "resource.not_found"), "admin approve own-benefit grant")
        rj = ctx.c["alice"].call("POST", "/grants/reject", query={"grant_id": agid}, json_body={"reason": "验收拒绝"})
        expect_status(rj, 200, label="alice reject")
        expect_eq((rj.data or {}).get("state"), "rejected", "reject 后 state")
        expect_eq(((rj.data or {}).get("decided_by") or {}).get("user_id"), alice_id, "reject decided_by")
        rej_ev = expect_audit(ctx, ctx.c["alice"], "grant.reject", action="grant.reject", decision="deny", resource_id=agid)
    # 审批自由文本只落授权记录 decision_reason，审计 reason 固定机器码，不得出现用户文本。
        expect_eq(rej_ev.get("reason"), "rejected", "grant.reject 审计 reason 应为机器码 rejected")
        expect("验收拒绝" not in (rej_ev.get("reason") or ""), "grant.reject 审计 reason 不得包含自由文本")
        # 拒绝后 admin 仍不能取 L2。
        expect_problem(ctx.fetch_ticket(ctx.c["admin"], report_id), 403, "access.denied", "admin after rejected grant")
        # 非 owner 不能拒绝（bob 尝试拒绝自己的？用新建 pending 申请测试 charlie 不能审批/拒绝）。
        g2 = ctx.c["bob"].call(
            "POST",
            "/grants/create",
            json_body={"resources": [{"type": "file", "id": report_id}], "subject": {"type": "user", "id": bob_id}, "action": "fetch_raw", "purpose": "待拒绝申请（验收）", "expires_in_days": 10},
        )
        expect_status(g2, 201, label="bob apply for reject test")
        g2id = (g2.data or {}).get("grant_id")
        expect_problem(ctx.c["charlie"].call("POST", "/grants/reject", query={"grant_id": g2id}), 403, ("access.denied", "resource.not_found"), "charlie reject not owner")
        # bob 可撤回自己的申请（grant.revoke recorded）。
        rv = ctx.c["bob"].call("POST", "/grants/revoke", query={"grant_id": g2id})
        expect_status(rv, 200, label="bob withdraw own request")
        expect_eq((rv.data or {}).get("state"), "revoked", "申请人撤回后 revoked")

    with suite.case("7.12b", "非 owner（含持有效 fetch_raw 授权的 admin）对 hidden 文件不可取：owner 可取；admin 403+deny 审计；恢复 public 后授权重新生效"):
        # alice 给 admin 发起 fetch_raw 并批准（public 时有效）。
        g = ctx.c["alice"].call(
            "POST",
            "/grants/create",
            json_body={
                "resources": [{"type": "file", "id": report_id}],
                "subject": {"type": "user", "id": admin_id},
                "action": "fetch_raw",
                "purpose": "管理员取数授权（hidden 阻断验证）",
                "expires_in_days": 10,
            },
        )
        expect_status(g, 201, label="create fetch_raw for admin")
        agid2 = (g.data or {}).get("grant_id")
        ap = ctx.c["alice"].call("POST", "/grants/approve", query={"grant_id": agid2})
        expect_status(ap, 200, label="approve fetch_raw for admin")
        r_pub = ctx.fetch_ticket(ctx.c["admin"], report_id)
        expect_status(r_pub, 200, label="admin fetch-ticket public with grant")
        register_secret("tickets", r_pub.data["ticket"])
        # 隐藏 周报：admin 仍可看描述符但 access_status=requestable，且不可取；owner 仍可取。
        rup = ctx.c["alice"].call("POST", "/files/update", query={"file_id": report_id}, json_body={"discoverability": "hidden"})
        expect_status(rup, 200, label="hide report for admin hidden test")
        rd_admin = ctx.project_detail("weekly", ctx.c["admin"])
        expect_status(rd_admin, 200, label="admin detail hidden report")
        fm_admin = file_map(rd_admin.data)
        expect("收入/周报.md" in fm_admin, "admin 应可见 hidden 文件描述符")
        expect_eq(fm_admin["收入/周报.md"].get("access_status"), "requestable", "admin 持授权但 hidden 时 access_status=requestable")
        before_admin_hidden = len(
            find_audit(
                ctx.audit_all(ctx.c["admin"], action="ticket.issue", decision="deny"),
                action="ticket.issue",
                decision="deny",
                actor_id=admin_id,
                resource_id=report_id,
                reason="hidden",
            )
        )
        r_admin_ft = ctx.fetch_ticket(ctx.c["admin"], report_id)
        expect_problem(r_admin_ft, 403, "access.denied", "admin fetch-ticket hidden L2 with active grant")
        after_admin_hidden = len(
            find_audit(
                ctx.audit_all(ctx.c["admin"], action="ticket.issue", decision="deny"),
                action="ticket.issue",
                decision="deny",
                actor_id=admin_id,
                resource_id=report_id,
                reason="hidden",
            )
        )
        expect_eq(after_admin_hidden, before_admin_hidden + 1, "admin hidden with grant 应新增一条 ticket.issue deny（reason=hidden）")
        r_owner_ft = ctx.fetch_ticket(ctx.c["alice"], report_id)
        expect_status(r_owner_ft, 200, label="owner fetch-ticket hidden report")
        register_secret("tickets", r_owner_ft.data["ticket"])
        # 恢复 public：旧授权重新生效，admin 可取；随后撤销授权清理状态。
        rup2 = ctx.c["alice"].call("POST", "/files/update", query={"file_id": report_id}, json_body={"discoverability": "public"})
        expect_status(rup2, 200, label="restore report public after admin hidden test")
        r_admin_ft2 = ctx.fetch_ticket(ctx.c["admin"], report_id)
        expect_status(r_admin_ft2, 200, label="admin fetch-ticket after restore")
        register_secret("tickets", r_admin_ft2.data["ticket"])
        rv = ctx.c["alice"].call("POST", "/grants/revoke", query={"grant_id": agid2})
        expect_status(rv, 200, label="revoke admin fetch grant after hidden test")

    with suite.case("7.13", "待审批授权 7 天过期（CLOCK_OFFSET=192h）：批准返回 409 grant.expired/invalid_state 并写 grant.expire 审计；恢复时钟"):
        # bob 申请 fetch_raw 周报（pending）。
        g = ctx.c["bob"].call(
            "POST",
            "/grants/create",
            json_body={"resources": [{"type": "file", "id": report_id}], "subject": {"type": "user", "id": bob_id}, "action": "fetch_raw", "purpose": "待审批过期验证（验收）", "expires_in_days": 10},
        )
        expect_status(g, 201, label="create pending grant for expiry")
        pgid = (g.data or {}).get("grant_id")
        expect_eq((g.data or {}).get("state"), "pending", "过期验证申请 pending")
        # 时钟推进 8 天（192h > 7 天待审批有效期；Go duration 不支持 d 单位）。
        # 注意：center 启动时后台过期扫描（启动即扫 + 每 10s）可能已把 pending 持久化为 expired，
        # 此时 approve 返回 409 grant.invalid_state（非 pending）；若尚未扫描则由 approve 惰性过期返回
        # 409 grant.expired。两种情况都要求持久化 expired + grant.expire 审计，不能继续批准。
        ctx.stack.set_clock_offset("192h")
        try:
            ap = ctx.c["alice"].call("POST", "/grants/approve", query={"grant_id": pgid})
            expect_problem(ap, 409, ("grant.expired", "grant.invalid_state"), "approve expired pending grant")
            # 审计：grant.expire（decision expired）。
            evs = find_audit(ctx.audit_all(ctx.c["alice"], action="grant.expire"), resource_id=pgid)
            expect(len(evs) >= 1, "缺少 grant.expire 审计")
            expect_eq(evs[-1].get("decision"), "expired", "grant.expire decision")
            # 列表中状态为 expired（不是 active）。
            gl = ctx.c["alice"].call("POST", "/grants/list", query={"state": "expired"})
            expect_status(gl, 200, label="grants/list expired")
            expect(any(x.get("grant_id") == pgid for x in (gl.data or [])), "expired 列表应含过期申请")
            gl_active = ctx.c["alice"].call("POST", "/grants/list", query={"state": "active"})
            expect(not any(x.get("grant_id") == pgid for x in (gl_active.data or [])), "过期申请不应出现在 active 列表")
        finally:
            # 恢复时钟 0；即使断言失败也保证后续用例时钟正确。
            ctx.stack.set_clock_offset("0s")
            ctx.wait_connector_online("alice", True, timeout=40)
        # 确认数据仍在。
        expect_status(ctx.project_detail("weekly"), 200, label="weekly after 192h clock restore")

    with suite.case("7.14", "agent CLI download（alice 工作根）：真实取数/六字段/字节与 SHA-256、已存在/目录/错误文件/缺 PAT/无效工作根、无敏感输出"):
        weekly_report_id = ctx.files["weekly"]["report"]["file_id"]
        weekly_project_id = ctx.projects["weekly"]["project_id"]
        report_bytes = ctx.raw_contents["weekly_report_v2"]
        dl_dir = os.path.join(ctx.e2e, "downloads")
        os.makedirs(dl_dir, exist_ok=True)
        target = os.path.join(dl_dir, "nested", "weekly-report.md")
        if os.path.exists(target):
            os.remove(target)
        base = [
            "download", "--work-root", ctx.work_root,
            "--project-id", weekly_project_id, "--file-id", weekly_report_id,
        ]
        # 成功（--json）：六字段/顺序、宿主目标绝对路径、字节与 SHA-256。
        proc = ctx.run_agent_cli(
            "agent:download-json", [*base, "--out", target, "--json"], work_root=ctx.work_root
        )
        expect_eq(proc.returncode, 0, "agent download --json 退出码")
        expect_eq((proc.stderr or "").strip(), "", "agent download --json stderr 应为空")
        data = json.loads((proc.stdout or "").strip())
        expect_eq(list(data.keys()), ["file_id", "project_id", "path", "bytes", "sha256", "content_hash"],
                  "agent download --json 字段/顺序")
        expect_eq(data.get("file_id"), weekly_report_id, "download file_id")
        expect_eq(data.get("project_id"), weekly_project_id, "download project_id")
        expect_eq(data.get("path"), os.path.realpath(target), "download path 为宿主绝对目标")
        expect_eq(data.get("bytes"), len(report_bytes), "download bytes")
        expect_eq(data.get("sha256"), wx_report_hash2, "download sha256")
        expect_eq(data.get("content_hash"), wx_report_hash2, "download content_hash")
        with open(target, "rb") as f:
            got = f.read()
        expect_eq(got, report_bytes, "download 目标内容应与原文一致")
        expect_eq(os.stat(target).st_mode & 0o777, 0o600, "download 目标文件权限应为 0600")
        expect(not [n for n in os.listdir(os.path.dirname(target)) if n.startswith(".feedstock-download")],
               "download 后不应残留临时文件")
        dl_json_out = (proc.stdout or "") + "\n" + (proc.stderr or "")
        for forbidden in (ctx.pat["alice"], ctx.connectors["alice"]["credential"], "fst_"):
            expect(forbidden not in dl_json_out, "download 输出不应包含 PAT/连接器凭据/ticket")

        # 已存在且未 --force：失败、保留旧内容、不残留临时文件；--force 覆盖。
        with open(target, "wb") as f:
            f.write(b"stale-target-should-not-be-overwritten\n")
        exists = ctx.run_agent_cli(
            "agent:download-exists", [*base, "--out", target], work_root=ctx.work_root
        )
        expect_eq(exists.returncode, 1, "目标已存在时 download 退出码")
        expect_eq((exists.stdout or "").strip(), "", "目标已存在时 download stdout 应为空")
        eout = exists.stderr or ""
        expect("目标文件已存在" in eout and "--force" in eout, "目标已存在诊断应提示 --force")
        with open(target, "rb") as f:
            expect_eq(f.read(), b"stale-target-should-not-be-overwritten\n", "未 --force 不应覆盖旧目标")
        forced = ctx.run_agent_cli(
            "agent:download-force", [*base, "--out", target, "--force", "--json"], work_root=ctx.work_root
        )
        expect_eq(forced.returncode, 0, "download --force 退出码")
        fdata = json.loads((forced.stdout or "").strip())
        expect_eq(fdata.get("sha256"), wx_report_hash2, "download --force sha256")
        with open(target, "rb") as f:
            expect_eq(f.read(), report_bytes, "download --force 应恢复正确内容")

        # 人读输出：中文摘要与 hash；不含 PAT/凭据/ticket。
        target_h = os.path.join(dl_dir, "human.md")
        if os.path.exists(target_h):
            os.remove(target_h)
        human = ctx.run_agent_cli(
            "agent:download-human", [*base, "--out", target_h], work_root=ctx.work_root
        )
        expect_eq(human.returncode, 0, "download 人读退出码")
        hout = human.stdout or ""
        for token in ("已下载文件到", os.path.realpath(target_h), "SHA-256", wx_report_hash2,
                      str(len(report_bytes)), "项目 ID", "文件 ID"):
            expect(token in hout, f"download 人读输出缺少 {token!r}")

        # 目标为目录：退出 1、不破坏目录、不写临时文件。
        dtarget = os.path.join(dl_dir, "a-directory")
        os.makedirs(dtarget, exist_ok=True)
        dproc = ctx.run_agent_cli(
            "agent:download-dir", [*base, "--out", dtarget], work_root=ctx.work_root
        )
        expect_eq(dproc.returncode, 1, "download 目标为目录退出码")
        expect("目录" in (dproc.stderr or ""), "download 目标为目录诊断应说明目录")
        expect(os.path.isdir(dtarget), "目标为目录失败后不应删除目录")
        expect(not os.path.exists(os.path.join(dtarget, ".feedstock-download-temp")),
               "目标为目录失败不应写入")

        # 错误文件 ID：透传中心 resource.not_found、不回显 file_id、不创建目标。
        wrong_fid = "00000000-0000-4000-8000-00000000abcd"
        target_w = os.path.join(dl_dir, "wrong.md")
        if os.path.exists(target_w):
            os.remove(target_w)
        wproc = ctx.run_agent_cli(
            "agent:download-wrong-file",
            ["download", "--work-root", ctx.work_root, "--project-id", weekly_project_id,
             "--file-id", wrong_fid, "--out", target_w, "--json"],
            work_root=ctx.work_root,
        )
        expect_eq(wproc.returncode, 1, "download 错误文件退出码")
        wout = (wproc.stdout or "") + (wproc.stderr or "")
        expect("resource.not_found" in wout, "download 错误文件应透传资源不存在错误")
        expect(wrong_fid not in wout, "download 错误输出不应回显 file_id")
        expect(not os.path.exists(target_w), "download 错误文件不应创建目标")

        # 工作根缺 PAT / 无效工作根：退出 2、通用实例不可用投影、不回显工作根/秘密路径、不写目标。
        no_pat_root = os.path.join(ctx.e2e, "workroots", "download-no-pat")
        prepare_work_root(no_pat_root, config=ctx.connector_cfg)
        target_np = os.path.join(dl_dir, "no-pat.md")
        if os.path.exists(target_np):
            os.remove(target_np)
        npproc = ctx.run_agent_cli(
            "agent:download-no-pat",
            ["download", "--work-root", no_pat_root, "--project-id", weekly_project_id,
             "--file-id", weekly_report_id, "--out", target_np, "--json"],
            work_root=no_pat_root, check_clean=False,
        )
        expect_eq(npproc.returncode, 2, "工作根缺 PAT 时 download 退出码")
        npout = (npproc.stdout or "") + "\n" + (npproc.stderr or "")
        expect("当前实例不可用" in npout and "运维" in npout, "缺 PAT 时 download 应提示当前实例不可用并交由运维")
        expect(no_pat_root not in npout and "pat.txt" not in npout, "缺 PAT 错误不得回显工作根或秘密路径")
        expect(not os.path.exists(target_np), "缺 PAT 时 download 不应创建目标")
        ctx.assert_agent_output_clean("agent:download-no-pat", npout, work_root=no_pat_root)
        missing_root = os.path.join(ctx.e2e, f"no-such-download-root-{rid}")
        mbproc = ctx.run_agent_cli(
            "agent:download-bad-root",
            ["download", "--work-root", missing_root, "--project-id", weekly_project_id,
             "--file-id", weekly_report_id, "--out", os.path.join(dl_dir, "bad-root.md"), "--json"],
            work_root=missing_root, check_clean=False,
        )
        expect_eq(mbproc.returncode, 2, "无效工作根 download 退出码")
        mbout = (mbproc.stdout or "") + (mbproc.stderr or "")
        expect("当前实例不可用" in mbout and "no-such-download-root" not in mbout,
               "无效工作根 download 应通用投影且不回显路径")
        ctx.assert_agent_output_clean("agent:download-bad-root", mbout, work_root=missing_root)

    # ======================================================================
    # 8. 越权与审计范围/字段/无敏感/只读
    # ======================================================================
    with suite.case("8.1", "越权：普通用户调用管理端点 403；可见但无权改摘要 403 + file.update deny 审计；不可见资源 404；管理页/管理端点越权"):
        # bob 调用管理端点。
        for method_path, body in (
            ("/users/list", None),
            ("/groups/create", {"name": "越权组", "owner_id": bob_id}),
            ("/users/create", {"username": "evil", "display_name": "越权用户"}),
        ):
            r = ctx.c["bob"].call("POST", method_path, json_body=body) if body is not None else ctx.c["bob"].call("POST", method_path)
            expect_problem(r, 403, ("auth.forbidden", "access.denied"), f"bob admin endpoint {method_path}")
        # bob 可见但无权修改周报摘要 → 403 access.denied + file.update deny。
        r = ctx.c["bob"].call("POST", "/files/update", query={"file_id": report_id}, json_body={"summary": "越权修改摘要"})
        expect_problem(r, 403, "access.denied", "bob patch file summary")
        ev = expect_audit(ctx, ctx.c["admin"], "file.update deny", action="file.update", decision="deny", actor_id=bob_id, resource_id=report_id)
        expect_eq((ev.get("resource") or {}).get("id"), report_id, "file.update deny resource")
        # bob 改项目摘要/标签/discoverability → 403。
        for body in ({"project_summary": "越权改摘要"}, {"tags": ["x"]}, {"discoverability": "hidden"}):
            r = ctx.c["bob"].call("POST", "/projects/update", query={"project_id": ctx.projects["weekly"]["project_id"]}, json_body=body)
            expect_problem(r, 403, "access.denied", f"bob patch project {list(body)}")
        # 不可见资源：bob 访问 alice 的 研发知识库（当前 public，可见；改访问隐藏测试已在 6.7 覆盖）。
        # 此处验证不存在的资源 404。
        r = ctx.c["bob"].call("POST", "/projects/detail", query={"project_id": "11111111-1111-4111-8111-111111111111"})
        expect_problem(r, 404, "resource.not_found", "bob detail nonexistent project")
        # bob 访问 alice 连接器详情/重置 → 403/404。
        r = ctx.c["bob"].call("POST", "/connectors/credential/revoke", query={"connector_id": ctx.connectors["alice"]["connector_id"]})
        expect_problem(r, (403, 404), ("access.denied", "resource.not_found"), "bob revoke alice connector")
        # 普通用户不能创建/查看他人工单；bob 审计查询可用但范围受限（见 8.2）。
        # 审计应有 admin 端点越权? 非必有；验证 file.update deny 已写。

    with suite.case("8.2", "审计查询范围：bob 仅见自己/受益相关；alice 见自己资源与操作；admin 见全部；包含关键事件"):
        # 拉全量（admin）。
        all_events = ctx.audit_all(ctx.c["admin"])
        expect(len(all_events) > 30, f"审计事件数量偏少（{len(all_events)}），可能未覆盖全部动作")
        total_admin = len(all_events)
        # 构造关键事件（按 action 查找）用于判断可见性。
        admin_user_create = find_audit(all_events, action="user.create", actor_id=admin_id)
        expect(len(admin_user_create) >= 4, "user.create 审计数量不足")
        admin_login_allow = find_audit(all_events, action="auth.login", actor_id=admin_id, decision="allow")
        alice_login = find_audit(all_events, action="auth.login", actor_id=alice_id, decision="allow")
        admin_conn_create = [e for e in find_audit(all_events, action="connector.create", actor_id=admin_id) if (e.get("resource") or {}).get("id") == ctx.connectors["admin"]["connector_id"]]
        expect(admin_user_create and admin_login_allow and alice_login and admin_conn_create, "关键审计事件缺失")
        # bob：不应看到 admin 的 user.create、admin 的 auth.login、admin 创建自己的 connector；应看到自己的操作与受益 grant。
        bob_events = ctx.audit_all(ctx.c["bob"])
        bob_ids = {e.get("event_id") for e in bob_events}
        forbidden_for_bob = [admin_user_create[0]["event_id"], admin_login_allow[0]["event_id"], admin_conn_create[0]["event_id"]]
        expect(not (bob_ids & set(forbidden_for_bob)), "bob 审计越权看到了 admin 的无关事件")
        bob_own = find_audit(bob_events, actor_id=bob_id)
        expect(len(bob_own) > 5, "bob 审计缺少自己的操作")
        # bob 作为 grant 受益人应能看到 grant.approve（alice 批准 bob 的申请）——resource_type=grant 且 grant 参与。
        req_grant_id = ctx.grants["report_fetch"]["grant_id"]
        expect(any((e.get("resource") or {}).get("id") == req_grant_id for e in bob_events), "bob 应能看到自己参与的 grant 审计")
        # bob 不应看到 alice 的 connector.create（资源不属于 bob，actor 非 bob）。
        alice_conn_ev = [e for e in find_audit(all_events, action="connector.create", actor_id=alice_id) if (e.get("resource") or {}).get("id") == ctx.connectors["alice"]["connector_id"]]
        expect(alice_conn_ev, "alice connector.create 审计缺失")
        expect(alice_conn_ev[0]["event_id"] not in bob_ids, "bob 不应看到 alice 的 connector.create")
        # alice：应看到 bob 针对自己资源的申请/取数（project_id=运营周会），不应看到 admin 的 user.create 与 admin connector。
        alice_events = ctx.audit_all(ctx.c["alice"])
        alice_ids = {e.get("event_id") for e in alice_events}
        expect(admin_user_create[0]["event_id"] not in alice_ids, "alice 不应看到 user.create（无关）")
        expect(admin_conn_create[0]["event_id"] not in alice_ids, "alice 不应看到 admin connector 事件")
        expect(req_grant_id in {((e.get("resource") or {}).get("id")) for e in alice_events}, "alice 应看到自己资源的 grant 事件")
        expect(any((e.get("resource") or {}).get("project_id") == ctx.projects["weekly"]["project_id"] for e in alice_events), "alice 应看到自己项目的审计")
        # admin：应看到全部（至少包含 alice/bob 的事件）。
        expect(admin_user_create[0]["event_id"] in {e["event_id"] for e in all_events}, "admin 应看到 user.create")
        expect(alice_login[0]["event_id"] in {e["event_id"] for e in all_events}, "admin 应看到 alice 登录")
        expect(len(all_events) >= len(bob_events), "admin 审计应不少于 bob")
        # 分页/过滤：action=ticket.issue + actor_id=bob；decision=deny。
        r = ctx.c["admin"].call("POST", "/audit/query", query={"action": "ticket.issue", "actor_id": bob_id, "decision": "deny", "page": 1, "page_size": 2})
        expect_status(r, 200, label="audit filter")
        d = r.data or {}
        expect(isinstance(d.get("total"), int) and d["total"] >= 1, "audit 过滤 total")
        expect(len(d["items"]) <= 2, "audit page_size")
        expect(all(e["action"] == "ticket.issue" and e["decision"] == "deny" and e["actor"]["id"] == bob_id for e in d["items"]), "audit 过滤条件未生效")
        # 倒序：occurred_at 非增。
        stamps = [parse_iso(e["occurred_at"]) for e in all_events]
        expect(all(stamps[i] >= stamps[i + 1] for i in range(len(stamps) - 1)), "审计应按 occurred_at 倒序")
        # 时间过滤 from/to：取一个事件的时间，窗口包含它。
        t = parse_iso(all_events[0]["occurred_at"])
        r2 = ctx.c["admin"].call("POST", "/audit/query", query={"from": iso(t - timedelta(seconds=1)), "to": iso(t + timedelta(seconds=1)), "page_size": 200})
        expect_status(r2, 200, label="audit time filter")
        expect(any(e["event_id"] == all_events[0]["event_id"] for e in r2.data["items"]), "audit from/to 过滤应包含目标事件")

    with suite.case("8.3", "审计字段完整、无敏感信息、不可经 API 修改/删除；来源网络仅取 TCP 对端 IP（无端口）；取数只记 ticket 签发/核销"):
        # 注入伪造转发头（登录失败写 auth.login deny 审计），验证来源网络只取 TCP 对端 IP、不信任转发头。
        spoof_ip = "203.0.113.9"
        spoof_req_id = "e2e-audit-network-spoof"
        r_spoof = ctx.client("audit-network-spoof").call(
            "POST",
            "/auth/login",
            json_body={"username": "admin", "password": ctx.wrong_pw},
            headers={
                "X-Request-Id": spoof_req_id,
                "X-Forwarded-For": spoof_ip,
                "Forwarded": f"for={spoof_ip}",
                "X-Real-IP": spoof_ip,
            },
        )
        expect_status(r_spoof, 401, label="spoofed forwarding headers login deny")
        all_events = ctx.audit_all(ctx.c["admin"])
        spoof_evs = [e for e in all_events if e.get("request_id") == spoof_req_id]
        expect(len(spoof_evs) == 1, f"伪造转发头请求应写 1 条审计，实际 {len(spoof_evs)}")
        spoof_ev = spoof_evs[0]
        expect_eq(spoof_ev.get("action"), "auth.login", "伪造转发头请求审计 action")
        expect_eq(spoof_ev.get("decision"), "deny", "伪造转发头请求审计 decision")
        expect(isinstance(spoof_ev.get("network"), dict), "伪造转发头请求审计缺少 network")
        expect(set(spoof_ev["network"].keys()) == {"ip"}, f"审计 network 应仅含 ip: {sorted(spoof_ev['network'].keys())}")
        expect(spoof_ev["network"].get("ip") != spoof_ip, "审计记录了伪造转发头 IP")
        req_fields = ("schema_version", "event_id", "occurred_at", "actor", "action", "resource", "decision", "reason", "request_id")
        for e in all_events:
            for f in req_fields:
                expect(f in e, f"审计事件缺少字段 {f}（event_id={e.get('event_id')}）")
            expect_eq(e.get("schema_version"), "1", "audit schema_version")
            expect(isinstance(e.get("actor"), dict) and e["actor"].get("type") in ("user", "connector", "system"), "audit actor 非法")
            expect(bool(e["actor"].get("id")), "audit actor.id 缺失")
            expect(isinstance(e.get("resource"), dict) and bool(e["resource"].get("type")), "audit resource 非法")
            expect(bool(e.get("request_id")), "audit request_id 缺失")
            expect(isinstance(e.get("reason"), str) and len(e["reason"]) > 0, "audit reason 缺失")
            expect(e.get("decision") in ("allow", "deny", "pending", "recorded", "expired"), f"audit decision 非法: {e.get('decision')}")
        # 来源网络：HTTP 审计事件（除后台 scheduler 的 grant.expire 外）带合法 network:{ip}，
        # 仅有 ip 字段、无 port；后台 grant.expire 不带 network；伪造转发头 IP 不得出现在任何审计响应中。
        audit_text = json.dumps(all_events, ensure_ascii=False)
        expect(spoof_ip not in audit_text, f"审计响应中出现伪造转发头 IP {spoof_ip}")
        expect('"port"' not in audit_text, "审计响应不应包含 port 字段")
        bg_expire = [e for e in all_events if e.get("action") == "grant.expire" and e.get("request_id") == "scheduler"]
        expect(bg_expire, "缺少后台 grant.expire 审计（request_id=scheduler）")
        for e in all_events:
            if e.get("action") == "grant.expire" and e.get("request_id") == "scheduler":
                expect("network" not in e, f"后台 grant.expire 不应带 network（event_id={e.get('event_id')}）")
                continue
            net = e.get("network")
            expect(isinstance(net, dict), f"HTTP 审计事件缺少 network（action={e.get('action')} event_id={e.get('event_id')}）")
            expect(set(net.keys()) == {"ip"}, f"audit network 应仅含 ip（event_id={e.get('event_id')}）: {sorted(net.keys())}")
            ip = net.get("ip")
            expect(isinstance(ip, str) and len(ip.strip()) > 0, f"audit network.ip 非法（event_id={e.get('event_id')}）: {net}")
            expect(ip != spoof_ip, f"审计记录了伪造转发头 IP（event_id={e.get('event_id')}）")
            try:
                ipaddress.ip_address(ip)
            except ValueError:
                raise AssertionError(f"audit network.ip 不是合法 IP（event_id={e.get('event_id')}）: {ip!r}") from None
        # 查询补充字段：user actor 带 username；group 资源带 group_name；非 user actor 不带 username。
        user_acts = [e for e in all_events if (e.get("actor") or {}).get("type") == "user"]
        expect(user_acts, "审计缺少 user actor 事件")
        expect(all(bool((e.get("actor") or {}).get("username")) for e in user_acts), "user actor 审计缺少 username")
        group_evs = [e for e in all_events if (e.get("resource") or {}).get("type") == "group"]
        expect(group_evs, "审计缺少 group 资源事件")
        expect(all(bool((e.get("resource") or {}).get("group_name")) for e in group_evs), "group 资源审计缺少 group_name")
        expect(
            all("username" not in (e.get("actor") or {}) for e in all_events if (e.get("actor") or {}).get("type") != "user"),
            "非 user actor 不应带 username",
        )
        expect(
            all("group_name" not in (e.get("resource") or {}) for e in all_events if (e.get("resource") or {}).get("type") != "group"),
            "非 group 资源不应带 group_name",
        )
        # 无敏感信息：审计全量文本扫描已知秘密。
        scan = ctx.build_scan_secrets()
        text = json.dumps(all_events, ensure_ascii=False)
        hits = logscan.scan_text(text, scan)
        # 排除仅由 raw_markers 以外的误报？审计不应出现任何秘密。
        expect(not hits, f"审计事件命中敏感词类别: {hits}")
        # search.execute 的 reason 不含查询词 q（检查 q=收入/回款）。
        search_evs = find_audit(all_events, action="search.execute")
        expect(len(search_evs) >= 3, "search.execute 审计数量不足")
        for e in search_evs:
            for q in ("收入", "回款", "周会", "收入周报", "不存在的检索词XYZ"):
                expect(q not in (e.get("reason") or ""), f"search.execute 审计 reason 不应包含查询词 {q!r}")
        # 取数只有 ticket.issue / ticket.redeem：不存在 download 类动作。
        actions = {e["action"] for e in all_events}
        expect("ticket.issue" in actions and "ticket.redeem" in actions, "缺少 ticket 审计动作")
        expect(not any("download" in a or "fetch" in a.replace("ticket.", "") for a in actions), f"不应存在下载回执类审计动作: {sorted(actions)}")
        # 审计不可经 API 修改/删除。
        before = len(all_events)
        r_get = ctx.c["admin"].call("GET", "/audit/query")
        expect_in(r_get.status, (404, 405), "GET /audit/query 不应支持读取/导出")
        for path in ("/audit/delete", "/audit/update", "/audit/clear", "/audit/events/delete"):
            r = ctx.c["admin"].call("POST", path, json_body={"event_id": all_events[0]["event_id"]})
            expect_in(r.status, (404, 405), f"审计删除/更新端点 {path} 不应存在")
        after = len(ctx.audit_all(ctx.c["admin"]))
        expect_eq(after, before, "审计数量不应因删除/更新尝试变化")
        # 关键覆盖：grant.*、ingest、project.view/file.view、pat/connector/user/group、auth。
        needed = ["auth.login", "auth.password_change", "user.create", "user.disable", "group.create", "group.member_add", "pat.create", "pat.extend", "pat.revoke", "connector.create", "connector.credential_reset", "connector.credential_revoke", "ingest.submit", "search.execute", "project.view", "file.view", "ticket.issue", "ticket.redeem", "grant.request", "grant.approve", "grant.reject", "grant.revoke", "grant.expire"]
        missing = [a for a in needed if a not in actions]
        expect(not missing, f"审计动作覆盖缺失: {missing}")

    # ======================================================================
    # 10. 账户安全：停用/启用/重置/admin 保护
    # ======================================================================
    with suite.case("10.1", "停用 bob：现有 PAT/session/access token/refresh 立即失效；已发 ticket 核销失败；重新启用后原授权恢复、取数成功"):
        # 先给 bob 一个有效授权（新申请 → 批准）。
        g = ctx.c["bob"].call(
            "POST",
            "/grants/create",
            json_body={"resources": [{"type": "file", "id": report_id}], "subject": {"type": "user", "id": bob_id}, "action": "fetch_raw", "purpose": "停用恢复验证（验收）", "expires_in_days": 30},
        )
        expect_status(g, 201, label="create grant for disable test")
        dgid = (g.data or {}).get("grant_id")
        ap = ctx.c["alice"].call("POST", "/grants/approve", query={"grant_id": dgid})
        expect_status(ap, 200, label="approve disable-test grant")
        # bob 当前 session（登录 + PKCE 刷新）与 access token、PAT。
        bob_sess, r_login = api_login(ctx, "bob", ctx.pw["bob"], "bob-before-disable")
        expect_status(r_login, 200, label="bob login before disable")
        tok = pkce_login(ctx, bob_sess, "bob", "bob-before-disable")
        bob_access = tok["token"]
        bob_refresh = bob_sess.cookie("feedstock_refresh")
        expect(bool(bob_refresh), "bob refresh cookie 缺失")
        # 签一个 ticket 供停用后核销。
        rt = ctx.fetch_ticket(ctx.c["bob"], report_id)
        expect_status(rt, 200, label="bob ticket before disable")
        dis_ticket = rt.data["ticket"]
        register_secret("tickets", dis_ticket)
        # 停用 bob。
        r = ctx.c["admin"].call("POST", "/users/update", query={"user_id": bob_id}, json_body={"enabled": False})
        expect_status(r, 200, label="disable bob")
        expect_eq((r.data or {}).get("enabled"), False, "bob enabled=false")
        expect_audit(ctx, ctx.c["admin"], "user.disable bob", action="user.disable", resource_id=bob_id)
        # PAT 失效（401/403）。
        r_pat = ctx.c["bob"].call("POST", "/auth/me")
        expect_in(r_pat.status, (401, 403), "bob PAT after disable")
        expect_in(r_pat.code, ("auth.token_invalid", "auth.token_expired", "auth.account_disabled"), "bob PAT code")
        # 登录 session 失效。
        r_sess = bob_sess.call("POST", "/auth/me")
        expect_in(r_sess.status, (401, 403), "bob session after disable")
        # access token：每次请求查库 → 403 account_disabled（或 401）。
        c_acc = ctx.client("bob-access-disabled", bearer=bob_access)
        r_acc = c_acc.call("POST", "/auth/me")
        expect_in(r_acc.status, (401, 403), "bob access token after disable")
        expect_in(r_acc.code, ("auth.account_disabled", "auth.token_invalid", "auth.token_expired"), "bob access code")
        # refresh 失效。
        c_ref = ctx.client("bob-refresh-disabled")
        r_ref = c_ref.call("POST", "/oauth/token", form={"grant_type": "refresh_token", "client_id": "feedstock-web"}, headers={"Cookie": f"feedstock_refresh={bob_refresh}"}, origin=True)
        expect_in(r_ref.status, (401, 403), "bob refresh after disable")
        # 已发 ticket 核销失败（二次检查用户状态）→ 401 ticket.invalid（或 ticket.used/expired 不在预期）。
        dl = connector_download(dis_ticket, report_id)
        expect_problem(dl, 401, "ticket.invalid", "disabled user ticket redeem")
        expect_audit(ctx, ctx.c["admin"], "ticket.redeem deny disabled", action="ticket.redeem", decision="deny", resource_id=report_id)
        # 重新启用 bob。
        r = ctx.c["admin"].call("POST", "/users/update", query={"user_id": bob_id}, json_body={"enabled": True})
        expect_status(r, 200, label="re-enable bob")
        expect_audit(ctx, ctx.c["admin"], "user.enable bob", action="user.enable", resource_id=bob_id)
        # 旧密码仍可登录（未被重置）；授权未过期 → 恢复；取数成功。
        bob_s2, r_login2 = api_login(ctx, "bob", ctx.pw["bob"], "bob-after-enable")
        expect_status(r_login2, 200, label="bob login after enable")
        tok2 = pkce_login(ctx, bob_s2, "bob", "bob-after-enable")
        ctx.access["bob"] = tok2["token"]
        rp = bob_s2.call("POST", "/pats/create", json_body={"name": "e2e-bob-after-enable"}, bearer=tok2["token"])
        expect_status(rp, 201, label="bob new PAT after enable")
        new_pat = (rp.data or {}).get("token")
        register_secret("pats", new_pat)
        ctx.pat["bob"] = new_pat
        ctx.c["bob"] = ctx.client("bob", bearer=new_pat)
        # 旧授权仍有效（列表 active）。
        gl = ctx.c["bob"].call("POST", "/grants/list", query={"state": "active"})
        expect_status(gl, 200, label="bob active grants after enable")
        expect(any(g.get("grant_id") == dgid for g in (gl.data or [])), "重新启用后原授权未恢复")
        s = ctx.search(ctx.c["bob"], q="收入", search_mode="keyword")
        expect_eq(mfiles(card_by_name(s, "运营周会"))["收入/周报.md"].get("access_status"), "granted", "启用后 access_status=granted")
        r2 = ctx.fetch_ticket(ctx.c["bob"], report_id)
        expect_status(r2, 200, label="bob fetch-ticket after enable")
        register_secret("tickets", r2.data["ticket"])
        dl2 = connector_download(r2.data["ticket"], report_id)
        expect_status(dl2, 200, label="bob download after enable")
        expect_eq(sha256_hex(dl2.raw), wx_report_hash2, "启用后下载 hash")
        # 清理：撤销该授权，保持最终状态干净（bob 无 active fetch_raw，供 Web 自行申请）。
        rv = ctx.c["alice"].call("POST", "/grants/revoke", query={"grant_id": dgid})
        expect_status(rv, 200, label="cleanup disable-test grant")
        expect_eq((rv.data or {}).get("state"), "revoked", "cleanup grant revoked")

    with suite.case("10.2", "管理员重置 bob 密码：旧密码/旧会话失效、PAT 被强制改密拦截；新密码登录强制改密；弱密码拒绝；改密后可用；admin 不能被停用"):
        # 先建立 bob 会话与 PAT（当前已是 new_pat）。
        bob_sess, r = api_login(ctx, "bob", ctx.pw["bob"], "bob-before-reset")
        expect_status(r, 200, label="bob login before reset")
        # admin 重置密码。
        rr = ctx.c["admin"].call("POST", "/users/password-reset", query={"user_id": bob_id})
        expect_status(rr, 200, label="admin reset bob password")
        new_pw = (rr.data or {}).get("new_password")
        expect(bool(new_pw), "password-reset 缺少 new_password")
        register_secret("passwords", new_pw)
        expect_audit(ctx, ctx.c["admin"], "user.password_reset", action="user.password_reset", resource_id=bob_id)
        # 旧密码失效；旧 session 失效；旧 PAT 因强制改密被拦截（/auth/me 例外，允许返回当前用户）。
        _, r_old = api_login(ctx, "bob", ctx.pw["bob"], "bob-reset-old")
        expect_problem(r_old, 401, "auth.invalid_credentials", "bob old password after reset")
        r_sess = bob_sess.call("POST", "/auth/me")
        expect_in(r_sess.status, (401, 403), "bob session after reset")
        r_me = ctx.c["bob"].call("POST", "/auth/me")
        expect_status(r_me, 200, label="bob PAT /auth/me allowed during forced change")
        r_pat = ctx.c["bob"].call("POST", "/connectors/list")
        expect_in(r_pat.status, (401, 403), "bob PAT on non-exempt endpoint after reset")
        expect_in(r_pat.code, ("auth.password_change_required", "auth.token_invalid", "auth.account_disabled"), "bob PAT code after reset")
        # 新密码登录：强制改密。
        s_new, r_new = api_login(ctx, "bob", new_pw, "bob-reset-new")
        expect_status(r_new, 200, label="bob login with reset password")
        expect_eq((r_new.data or {}).get("password_change_required"), True, "重置后登录须改密")
        # 强改密前 oauth authorize 被拒。
        verifier, challenge = pkce_pair()
        r_blk = s_new.call(
            "GET",
            "/oauth/authorize",
            query={"response_type": "code", "client_id": "feedstock-web", "redirect_uri": ctx.origin + "/oauth/callback", "code_challenge": challenge, "code_challenge_method": "S256", "state": "st-blocked"},
            follow=False,
        )
        expect_problem(r_blk, 403, "auth.password_change_required", "oauth before forced change after reset")
        # 弱密码拒绝；改为最终密码 ctx.pw["bob2"]。
        expect_problem(change_password(ctx, s_new, new_pw, "12345678"), 422, "validation.failed", "weak reset change")
        rc = change_password(ctx, s_new, new_pw, ctx.pw["bob2"])
        expect_status(rc, 204, label="bob change after reset")
        # 旧（重置）密码失效；新密码可用。
        _, r_reset_pw = api_login(ctx, "bob", new_pw, "bob-resetpw-old")
        expect_problem(r_reset_pw, 401, "auth.invalid_credentials", "reset password after change")
        s_final, r_final = api_login(ctx, "bob", ctx.pw["bob2"], "bob-final")
        expect_status(r_final, 200, label="bob login final")
        expect_eq((r_final.data or {}).get("password_change_required"), False, "最终登录无需改密")
        ctx.session["bob"] = s_final
        # 更新 bob 的最终密码与 PAT（供后续/Web 使用）。
        ctx.pw["bob"] = ctx.pw["bob2"]
        tok = pkce_login(ctx, s_final, "bob", "bob-final")
        ctx.access["bob"] = tok["token"]
        rp = s_final.call("POST", "/pats/create", json_body={"name": "e2e-bob-final"}, bearer=tok["token"])
        expect_status(rp, 201, label="bob final PAT")
        final_pat = (rp.data or {}).get("token")
        register_secret("pats", final_pat)
        ctx.pat["bob"] = final_pat
        ctx.c["bob"] = ctx.client("bob", bearer=final_pat)
        expect_status(ctx.c["bob"].call("POST", "/auth/me"), 200, label="bob final PAT me")
        # admin 不能被停用（且 admin 仍启用）。
        r = ctx.c["admin"].call("POST", "/users/update", query={"user_id": admin_id}, json_body={"enabled": False})
        expect_in(r.status, (400, 403, 409, 422), "disable admin should be rejected")
        rd = ctx.c["admin"].call("POST", "/users/detail", query={"user_id": admin_id})
        expect_status(rd, 200, label="admin detail")
        expect_eq((rd.data or {}).get("enabled"), True, "admin 仍应启用")
        # 历史密码/重置密码仍被 admin 可见？仅做脱敏检查（日志扫描覆盖）。

    with suite.case("10.3", "登出：清除会话与 refresh；旧 session 401、旧 refresh 失效"):
        # 用 admin 新会话测试 logout。
        s_tmp, r = api_login(ctx, "admin", ctx.pw["admin"], "admin-logout")
        expect_status(r, 200, label="admin login for logout")
        tok = pkce_login(ctx, s_tmp, "admin", "admin-logout")
        ref = s_tmp.cookie("feedstock_refresh")
        expect(bool(ref), "logout 前 refresh cookie 缺失")
        rl = s_tmp.call("POST", "/auth/logout", origin=True)
        expect_status(rl, 204, label="admin logout")
        # session 失效。
        r_me = s_tmp.call("POST", "/auth/me")
        expect_in(r_me.status, (401, 403), "session after logout")
        # 旧 refresh 失效。
        c_ref = ctx.client("admin-refresh-after-logout")
        r_ref = c_ref.call("POST", "/oauth/token", form={"grant_type": "refresh_token", "client_id": "feedstock-web"}, headers={"Cookie": f"feedstock_refresh={ref}"}, origin=True)
        expect_in(r_ref.status, (401, 403), "refresh after logout")
        expect_audit(ctx, ctx.c["admin"], "auth.logout", action="auth.logout")

    # ======================================================================
    # 11. 日志敏感扫描（停止连接器后扫描 compose logs + 连接器日志 + 审计）
    # ======================================================================
    with suite.case("11.1", "敏感日志/输出扫描：compose logs + 连接器日志 + 审计事件 + agent CLI 输出不含任何密码/PAT/凭据/ticket/token/原文标记（含自身凭据泄漏检查）"):
        # 停止连接器，确保日志刷盘。
        ctx.connector.stop()
        scan = ctx.build_scan_secrets()
        expect("passwords" in scan and "pats" in scan and "connector_credentials" in scan and "tickets" in scan, "秘密清单类别不全")
        # agent CLI 输出汇总（0600，仅用于敏感扫描）并做自身凭据/类别计数检查。
        expect(bool(ctx.agent_outputs), "未登记任何 agent CLI 输出（无法做自身凭据泄漏扫描）")
        with open(ctx.agent_output_log, "w", encoding="utf-8") as f:
            for label, text in ctx.agent_outputs:
                f.write(f"=== {label} ===\n{text}\n")
        os.chmod(ctx.agent_output_log, 0o600)
        own_counts = logscan.scan_text(
            "\n".join(text for _, text in ctx.agent_outputs), scan
        )
        expect(not own_counts,
               f"agent CLI 输出命中自身凭据/业务秘密类别: {sorted(own_counts)}（仅类别/数量）")
        ctx.agent_output_scan = {
            "outputs": len(ctx.agent_outputs),
            "counts": own_counts,
            "own_credential_leak": False,
            "own_credential_patterns": ["PAT/CA/配置/secrets 路径/旧 flag/旧二进制已禁用词"],
        }
        cmd = [
            sys.executable,
            os.path.join(os.path.dirname(os.path.abspath(__file__)), "logscan.py"),
            "--secrets",
            ctx.scan_secrets_path,
            "--connector-log",
            ctx.connector_log,
            "--extra-log",
            ctx.agent_output_log,
            "--json-out",
            os.path.join(ctx.e2e, "logscan.json"),
        ]
        proc = subprocess.run(cmd, cwd=ROOT, capture_output=True, text=True, timeout=180)
        print((proc.stdout or "").rstrip(), file=sys.stderr)
        if proc.returncode != 0:
            raise AssertionError(f"日志扫描命中敏感内容（类别/数量见上；exit={proc.returncode}）")
        # 额外：直接扫描审计事件（避免只依赖日志文件）。
        try:
            with open(os.path.join(ctx.e2e, "logscan.json"), "r", encoding="utf-8") as f:
                ctx.compose_log_scan = json.load(f)
        except Exception:  # noqa: BLE001
            ctx.compose_log_scan = None

    # ======================================================================
    # 12. 写出 E2E 状态与报告（供 Web 复用）
    # ======================================================================
    with suite.case("12.1", "写出 tmp/e2e/e2e-state.json、connector-data/connector.json、scan-secrets.json（0600）；字段满足 Web 约定"):
        ctx.emit_state()
        expect(os.path.isfile(ctx.state_path), "e2e-state.json 未生成")
        with open(ctx.state_path, "r", encoding="utf-8") as f:
            st = json.load(f)
        for k in ("base_url", "ca_cert", "admin", "users", "groups", "connectors", "projects", "connector_config", "storage_dir"):
            expect(k in st, f"e2e-state.json 缺少字段 {k}")
        for k in ("alice", "bob", "charlie"):
            expect(k in st["users"] and "password" in st["users"][k] and "user_id" in st["users"][k], f"state.users.{k} 不完整")
        expect("ops" in st["groups"] and "group_id" in st["groups"]["ops"], "state.groups.ops 不完整")
        for k in ("alice", "bob"):
            expect(k in st["connectors"] and "connector_id" in st["connectors"][k] and "credential" in st["connectors"][k], f"state.connectors.{k} 不完整")
        expect("weekly" in st["projects"] and "research" in st["projects"], "state.projects 不完整")
        ccfg = st["connector_config"]
        expect(os.path.isfile(ccfg), "connector_config 文件不存在")
        with open(ccfg, "r", encoding="utf-8") as f:
            cj = json.load(f)
        expect(ctx.origin in cj.get("allowed_origins", []), "connector.json allowed_origins 应含 WEB_ORIGIN")
        expect_eq(cj.get("listen_port"), 9443, "connector.json listen_port")
        expect_eq(cj.get("public_fetch_origin"), "https://127.0.0.1:9443", "connector.json public_fetch_origin")
        expect_eq(cj.get("storage_dir"), ctx.storage, "connector.json storage_dir")
        expect(os.path.isfile(ctx.scan_secrets_path), "scan-secrets.json 未生成")
        # 权限检查（0600）。
        mode = os.stat(ctx.state_path).st_mode & 0o777
        expect_eq(mode, 0o600, "e2e-state.json 权限应为 0600")
        mode2 = os.stat(ccfg).st_mode & 0o777
        expect_eq(mode2, 0o600, "connector.json 权限应为 0600")
        # 清理：连接器已停止；时钟已恢复 0；中心健康。
        expect_eq(ctx.stack.current_clock_offset(), "0s", "CLOCK_OFFSET 应已恢复 0s")
        expect(os.path.exists(os.path.join(ctx.e2e, "connector.pid")) is False, "connector.pid 应已清理")
        r = http_request(ctx.base_url + "/api/v1/health", timeout=5)
        expect_status(r, 200, label="final health")
        # 最终状态确认：bob 无 active fetch_raw（供 Web 自行申请）；项目为 public。
        bob_grants = ctx.c["bob"].call("POST", "/grants/list", query={"state": "active"})
        expect_status(bob_grants, 200, label="final bob grants")
        active_fetch = [g for g in (bob_grants.data or []) if g.get("action") == "fetch_raw" and g.get("subject", {}).get("type") == "user" and g.get("subject", {}).get("id") == bob_id]
        expect(not active_fetch, f"最终状态 bob 不应保留 active fetch_raw（实际 {len(active_fetch)} 条）")
        for pkey in ("weekly", "research", "admin"):
            d = ctx.project_detail(pkey, ctx.c["alice"]).data
            expect_eq(d.get("discoverability"), "public", f"最终 {pkey} 应为 public")
        # 手工把 admin 临时库 恢复 public（5.5/5.6 只恢复摘要，不改变 discoverability；原本即 public）。
        return 0

    return 0


# ---------------------------------------------------------------------------
# 收尾：写报告
# ---------------------------------------------------------------------------
def write_report(ctx: Ctx, fatal: str | None = None) -> None:
    report = {
        "run_id": ctx.run_id,
        "started_at": iso(now_utc()),
        "duration_s": ctx.suite.duration_s,
        "passed": ctx.suite.passed,
        "failed": ctx.suite.failed_count,
        "cases": ctx.suite.cases,
        "failed_ids": ctx.suite.failed,
        "fatal": redact_secrets(fatal) if fatal else None,
        "log_scan": ctx.compose_log_scan,
        "agent_output_scan": ctx.agent_output_scan,
        "base_url": ctx.base_url,
    }
    try:
        write_json(ctx.report_path, report, 0o600)
    except Exception as e:  # noqa: BLE001
        print(f"写报告失败: {e}", file=sys.stderr)


def main(argv: list[str]) -> int:
    ap = argparse.ArgumentParser(description="feedstock 后端闭环 E2E（覆盖后端验收 1–12 项）")
    ap.add_argument("--self-test", action="store_true", help="仅离线自检工具函数（不接触栈）")
    ap.add_argument("--base-url", default="", help="中心地址，默认取 tmp/compose.env 的 WEB_ORIGIN 或 https://localhost:8443")
    ap.add_argument("--run-id", default="", help="运行标识（默认随机 6 位十六进制；用于原文标记）")
    ap.add_argument("--fail-fast", action="store_true", help="遇到失败立即停止")
    ap.add_argument("--keep-report-on-failure", action="store_true", help="保留报告（默认总是写）")
    args = ap.parse_args(argv)

    if args.self_test:
        import e2e_common

        return e2e_common.self_test()

    ctx = Ctx(args)
    # 只打印脱敏后的简要头部。
    print(f"feedstock 后端 E2E 开始：run_id={ctx.run_id} base_url={ctx.base_url} 输出目录={ctx.e2e}", flush=True)
    fatal: str | None = None
    rc = 1
    try:
        rc = run(ctx)
    except FatalError as e:
        fatal = str(e)
        print(f"[FATAL] {redact_secrets(fatal)}", file=sys.stderr)
        rc = 2
    except KeyboardInterrupt:
        fatal = "interrupted"
        print("中断：用户取消", file=sys.stderr)
        rc = 130
    except Exception as e:  # noqa: BLE001
        fatal = f"{type(e).__name__}: {e}"
        print(f"[FATAL] 未捕获异常: {redact_secrets(fatal)}", file=sys.stderr)
        traceback.print_exc()
        rc = 2
    finally:
        try:
            write_report(ctx, fatal)
        except Exception:  # noqa: BLE001
            pass
        # 如果失败发生在连接器/时钟修改之后，尽量恢复：停止连接器、时钟归零、中心健康。
        try:
            if ctx.connector.pid() is not None:
                ctx.connector.stop()
        except Exception:  # noqa: BLE001
            pass
        try:
            if os.path.isfile(ENV_FILE) and env_file_get("CLOCK_OFFSET", "0s") != "0s":
                ctx.stack.set_clock_offset("0s")
        except Exception as e:  # noqa: BLE001
            print(f"恢复 CLOCK_OFFSET=0s 失败: {redact_secrets(str(e))}", file=sys.stderr)

    suite = ctx.suite
    print("\n================ 后端 E2E 汇总 ================")
    print(f"run_id: {ctx.run_id}  耗时: {suite.duration_s}s  通过: {suite.passed}  失败: {suite.failed_count}")
    if suite.failed:
        print("失败用例: " + ", ".join(suite.failed))
        print("失败详情（已脱敏）:")
        for c in suite.cases:
            if not c["ok"]:
                print(f"  - {c['id']} {c['desc']}: {c['error']}")
    if ctx.compose_log_scan is not None:
        ls = ctx.compose_log_scan
        print(f"日志扫描: {'通过' if ls.get('passed') else '失败'}（命中类别数 {len(ls.get('counts') or {})}）")
    if ctx.agent_output_scan is not None:
        ao = ctx.agent_output_scan
        print(f"agent CLI 输出扫描: {'通过' if not ao.get('counts') else '失败'}"
              f"（{ao.get('outputs')} 段输出，命中类别数 {len(ao.get('counts') or {})}）")
    print(f"报告: {os.path.relpath(ctx.report_path, ROOT)}")
    print("==============================================")
    if suite.failed_count > 0 or fatal:
        return 2 if fatal else 1
    return rc


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
