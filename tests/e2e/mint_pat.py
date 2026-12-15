#!/usr/bin/env python3
"""为打包冒烟/辅助脚本签发一个临时 PAT：登录 → PKCE → /pats/create。

只把 PAT 明文写到 stdout（供调用方放入环境变量）；进度/错误写 stderr，且不打印密码/token。
用法：
  python3 tests/e2e/mint_pat.py --state tmp/e2e/e2e-state.json --user alice
"""
from __future__ import annotations

import argparse
import json
import os
import sys
import urllib.parse

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

from e2e_common import CA_CERT, Client, env_file_get, expect, pkce_pair  # noqa: E402


def main(argv: list[str]) -> int:
    ap = argparse.ArgumentParser(description="签发临时 PAT（明文只写 stdout）")
    ap.add_argument("--state", default=os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "..", "tmp", "e2e", "e2e-state.json"))
    ap.add_argument("--user", required=True, choices=["admin", "alice", "bob", "charlie", "dave"])
    ap.add_argument("--base-url", default="")
    ap.add_argument("--ca", default=CA_CERT)
    ap.add_argument("--name", default="")
    args = ap.parse_args(argv)

    with open(args.state, "r", encoding="utf-8") as f:
        state = json.load(f)
    base = (args.base_url or state.get("base_url") or "https://localhost:8443").rstrip("/")
    origin = env_file_get("WEB_ORIGIN", base).rstrip("/")
    if args.user == "admin":
        acct = state["admin"]
        username = acct.get("username", "admin")
        password = acct["password"]
    else:
        acct = state["users"][args.user]
        username = acct["username"]
        password = acct["password"]

    c = Client(base, origin, ca=args.ca, name=f"mint-{args.user}")
    r = c.call("POST", "/auth/login", json_body={"username": username, "password": password}, origin=True)
    if r.status != 200:
        print(f"mint_pat: 登录失败 HTTP {r.status} code={r.code}", file=sys.stderr)
        return 1
    if (r.data or {}).get("password_change_required"):
        print("mint_pat: 账号仍处于强制改密状态，无法签发 PAT", file=sys.stderr)
        return 1
    verifier, challenge = pkce_pair()
    redirect = origin + "/oauth/callback"
    state_param = "st-mint"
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
    if ra.status != 302:
        print(f"mint_pat: authorize 失败 HTTP {ra.status} code={ra.code}", file=sys.stderr)
        return 1
    loc = ra.headers.get("Location") or ""
    qs = urllib.parse.parse_qs(urllib.parse.urlparse(loc).query)
    code = qs.get("code", [""])[0]
    if not code:
        print("mint_pat: authorize 未返回 code", file=sys.stderr)
        return 1
    rt = c.call(
        "POST",
        "/oauth/token",
        form={"grant_type": "authorization_code", "code": code, "client_id": "feedstock-web", "redirect_uri": redirect, "code_verifier": verifier},
        origin=True,
    )
    if rt.status != 200:
        print(f"mint_pat: token 失败 HTTP {rt.status} code={rt.code}", file=sys.stderr)
        return 1
    token = (rt.data or {}).get("access_token")
    expect(bool(token), "mint_pat: 缺少 access_token")
    name = args.name or f"mint-{args.user}"
    rp = c.call("POST", "/pats/create", json_body={"name": name, "expires_in_days": 1}, bearer=token)
    if rp.status != 201:
        print(f"mint_pat: 创建 PAT 失败 HTTP {rp.status} code={rp.code}", file=sys.stderr)
        return 1
    pat = (rp.data or {}).get("token")
    if not pat:
        print("mint_pat: 响应缺少 PAT", file=sys.stderr)
        return 1
    sys.stdout.write(pat + "\n")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
