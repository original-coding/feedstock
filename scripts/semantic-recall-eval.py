#!/usr/bin/env python3
"""feedstock 语义检索召回率评测（演示部署 / 可扩展到真实语料）。

做两件事：
  1. 实测（live）：登录演示部署，逐条以 `search_mode=semantic` 调真实 `/api/v1/search`，
     按查询集计算 Recall@1/3/5、MRR、零结果率、平均返回数与反例命中数，并按 --min-recall 门禁。
  2. 阈值扫描（sweep）：读取演示部署的 project/file 向量与 embedding 服务，模拟同一匹配/排序逻辑，
     在多个阈值下对比召回率、平均返回数与反例命中数，供调整 SEMANTIC_MIN_SCORE 使用。

查询集默认 `tests/semantic-recall/queries-demo.json`（演示语料 12 项目 / 29 文件，56 正例 + 4 反例）；
真实语料验收时复制该 JSON 并按同样字段替换/扩充（expected 为主要期望项目，acceptable 为可接受的其它项目；
Recall@k 以命中 expected ∪ acceptable 为准）。

用法：
  cd /home/lightning/work/feedstock-demo && ./demo.sh eval
  python3 scripts/semantic-recall-eval.py --dir /home/lightning/work/feedstock-demo
  python3 scripts/semantic-recall-eval.py --dir <target> --queries <queries.json> --min-recall 0.95 --json-out <report.json>

只依赖 Python 3 标准库与 Docker（读取演示部署的 DB/embedding 容器）；实测走 HTTPS + 部署 CA。
"""
from __future__ import annotations

import argparse
import json
import math
import os
import subprocess
import sys
import urllib.parse
from pathlib import Path

SCRIPT_DIR = Path(__file__).resolve().parent
ROOT = SCRIPT_DIR.parent  # 仓库根（或部署目录的 app/）
sys.path.insert(0, str(ROOT / "tests" / "e2e"))
import e2e_common as ec  # noqa: E402


def log(msg: str) -> None:
    print(msg, flush=True)


def read_env_file(path: Path) -> dict[str, str]:
    out: dict[str, str] = {}
    if not path.is_file():
        return out
    for line in path.read_text(encoding="utf-8").splitlines():
        line = line.strip()
        if not line or line.startswith("#") or "=" not in line:
            continue
        k, v = line.split("=", 1)
        out[k.strip()] = v.strip()
    return out


def resolve_target(args_dir: str) -> Path:
    candidates = []
    if args_dir:
        candidates.append(Path(args_dir))
    if os.environ.get("DEMO_DIR"):
        candidates.append(Path(os.environ["DEMO_DIR"]))
    if (ROOT / "deploy.env").is_file():
        candidates.append(ROOT)
    if (Path.cwd() / "deploy.env").is_file():
        candidates.append(Path.cwd())
    if (ROOT.parent / "deploy.env").is_file():
        candidates.append(ROOT.parent)
    candidates.append(Path("/home/lightning/work/feedstock-demo"))
    for c in candidates:
        c = c.resolve()
        if (c / "deploy.env").is_file() and (c / "app").is_dir():
            return c
    raise SystemExit("未找到演示部署目录：请用 --dir <部署目录>（目录内应有 deploy.env 与 app/）")


def load_queries(path: Path) -> tuple[list[dict], list[dict]]:
    data = json.loads(path.read_text(encoding="utf-8"))
    queries = data.get("queries") or []
    negatives = data.get("negative_queries") or []
    if not queries:
        raise SystemExit(f"查询集为空: {path}")
    for q in queries:
        if not q.get("query") or not q.get("expected"):
            raise SystemExit(f"查询集条目缺少 query/expected: {q}")
    return queries, negatives


def acceptable_set(q: dict) -> set[str]:
    return set(q.get("expected", [])) | set(q.get("acceptable", []))


def compute_metrics(ranked_lists: list[list[str]], queries: list[dict], negatives: list[list[str]]) -> dict:
    """ranked_lists 与 queries 对齐；返回 Recall@1/3/5、strict@5、MRR、零结果率、平均返回数、反例。"""
    n = len(queries)
    hit1 = hit3 = hit5 = strict5 = 0
    mrr = 0.0
    zero = 0
    total_results = 0
    by_cat: dict[str, list[int]] = {}
    misses: list[dict] = []
    for q, names in zip(queries, ranked_lists):
        acc = acceptable_set(q)
        cat = q.get("category", "-")
        by_cat.setdefault(cat, [0, 0])
        by_cat[cat][1] += 1
        total_results += len(names)
        if not names:
            zero += 1
        if names and names[0] in acc:
            hit1 += 1
        if any(nm in acc for nm in names[:3]):
            hit3 += 1
        if any(nm in acc for nm in names[:5]):
            hit5 += 1
            by_cat[cat][0] += 1
        if any(nm in set(q.get("expected", [])) for nm in names[:5]):
            strict5 += 1
        for i, nm in enumerate(names):
            if nm in acc:
                mrr += 1.0 / (i + 1)
                break
        if not any(nm in acc for nm in names[:5]):
            misses.append({"id": q.get("id"), "category": cat, "query": q["query"], "expected": q["expected"], "acceptable": q.get("acceptable", []), "top": names[:5]})
    return {
        "positive": n,
        "recall_at_1": hit1 / n if n else 0.0,
        "recall_at_3": hit3 / n if n else 0.0,
        "recall_at_5": hit5 / n if n else 0.0,
        "strict_recall_at_5": strict5 / n if n else 0.0,
        "mrr": mrr / n if n else 0.0,
        "zero_result_rate": zero / n if n else 0.0,
        "avg_results": total_results / n if n else 0.0,
        "by_category": {k: {"hit5": v[0], "total": v[1], "recall_at_5": (v[0] / v[1] if v[1] else 0.0)} for k, v in sorted(by_cat.items())},
        "misses": misses,
        "negative": {
            "count": len(negatives),
            "queries_with_hits": sum(1 for r in negatives if r),
            "total_results": sum(len(r) for r in negatives),
        },
    }


def pct(v: float) -> str:
    return f"{v * 100:.1f}%"


def login_api(base: str, origin: str, ca: str, username: str, password: str) -> ec.Client:
    """登录并换 OAuth access token（不创建 PAT，不修改账号状态）。"""
    session = ec.Client(base, origin, ca, name=f"{username}-login")
    r = session.call("POST", "/auth/login", json_body={"username": username, "password": password}, origin=True)
    if r.status != 200:
        raise RuntimeError(f"登录失败: HTTP {r.status} code={r.code}")
    verifier, challenge = ec.pkce_pair()
    state = "recall-eval"
    redirect_uri = origin + "/oauth/callback"
    ar = session.call(
        "GET",
        "/oauth/authorize",
        query={
            "response_type": "code",
            "client_id": "feedstock-web",
            "redirect_uri": redirect_uri,
            "code_challenge": challenge,
            "code_challenge_method": "S256",
            "state": state,
        },
        follow=False,
    )
    if ar.status not in (302, 303, 307):
        raise RuntimeError(f"OAuth authorize 失败: HTTP {ar.status} code={ar.code}")
    loc = ar.headers.get("Location", "")
    code = (urllib.parse.parse_qs(urllib.parse.urlparse(loc).query).get("code") or [""])[0]
    if not code:
        raise RuntimeError("OAuth authorize 未返回 code")
    tr = session.call(
        "POST",
        "/oauth/token",
        form={"grant_type": "authorization_code", "code": code, "client_id": "feedstock-web", "redirect_uri": redirect_uri, "code_verifier": verifier},
    )
    if tr.status != 200 or not (tr.data or {}).get("access_token"):
        raise RuntimeError(f"OAuth token 失败: HTTP {tr.status} code={tr.code}")
    client = ec.Client(base, origin, ca, name=f"{username}-access")
    client.set_bearer(tr.data["access_token"])
    me = client.call("POST", "/auth/me")
    if me.status != 200:
        raise RuntimeError(f"access token /auth/me 失败: HTTP {me.status}")
    return client


def run_live(base: str, ca: str, queries: list[dict], negatives: list[dict], username: str, password: str) -> tuple[dict, list[list[str]], list[list[str]]]:
    client = login_api(base, base, ca, username, password)
    lists: list[list[str]] = []
    for q in queries:
        r = client.call("POST", "/search", query={"q": q["query"], "search_mode": "semantic", "page": 1, "page_size": 200})
        if r.status != 200:
            raise RuntimeError(f"语义检索失败 query={q['query']!r}: HTTP {r.status} code={r.code}")
        items = (r.data or {}).get("items") or []
        lists.append([it.get("project_name", "") for it in items])
    neg_lists: list[list[str]] = []
    for q in negatives:
        r = client.call("POST", "/search", query={"q": q["query"], "search_mode": "semantic", "page": 1, "page_size": 200})
        if r.status != 200:
            raise RuntimeError(f"反例检索失败 query={q['query']!r}: HTTP {r.status} code={r.code}")
        items = (r.data or {}).get("items") or []
        neg_lists.append([it.get("project_name", "") for it in items])
    return compute_metrics(lists, queries, neg_lists), lists, neg_lists


def docker_exec(container: str, cmd: list[str], stdin: str | None = None, check: bool = True) -> str:
    proc = subprocess.run(["docker", "exec", "-i", container, *cmd], input=stdin, capture_output=True, text=True)
    if check and proc.returncode != 0:
        raise RuntimeError(f"docker exec {container} 失败: {proc.stderr.strip()[:300]}")
    return proc.stdout


def psql_rows(container: str, user: str, db: str, sql: str) -> list[list[str]]:
    out = docker_exec(container, ["psql", "-U", user, "-d", db, "-At", "-F", "\x1f", "-c", sql])
    return [line.split("\x1f") for line in out.splitlines() if line.strip()]


def embed_via_center(center_container: str, texts: list[str]) -> list[list[float]]:
    out: list[list[float]] = []
    for i in range(0, len(texts), 64):
        chunk = texts[i : i + 64]
        payload = json.dumps({"schema_version": "1", "texts": chunk})
        js = (
            "fetch('http://embedding:8080/v1/embed',{method:'POST',headers:{'content-type':'application/json'},"
            "body:JSON.stringify(" + payload + ")}).then(r=>r.text()).then(t=>process.stdout.write(t))"
        )
        raw = docker_exec(center_container, ["node", "-e", js])
        try:
            data = json.loads(raw)
        except json.JSONDecodeError as exc:
            raise RuntimeError(f"embedding 响应无法解析: {raw[:200]}") from exc
        vecs = data.get("vectors")
        if not vecs:
            raise RuntimeError(f"embedding 调用失败: {data}")
        out.extend(vecs)
    return out


def cos(a: list[float], b: list[float]) -> float:
    dot = sum(x * y for x, y in zip(a, b))
    na = math.sqrt(sum(x * x for x in a))
    nb = math.sqrt(sum(y * y for y in b))
    return dot / (na * nb) if na > 0 and nb > 0 else 0.0


def run_sweep(target: Path, queries: list[dict], negatives: list[dict], thresholds: list[float], env: dict[str, str], username: str) -> dict:
    app = target / "app"
    compose = read_env_file(app / "tmp" / "compose.env")
    project = env.get("COMPOSE_PROJECT_NAME") or "feedstock-demo"
    db_container = f"{project}-db-1"
    center_container = f"{project}-center-1"
    user = compose.get("POSTGRES_USER") or "feedstock"
    dbname = compose.get("POSTGRES_DB") or "feedstock"
    proj_rows = psql_rows(
        db_container,
        user,
        dbname,
        "SELECT p.project_id, p.project_name, p.updated_at, p.discoverability, u.username, pe.embedding::text "
        "FROM projects p JOIN users u ON u.user_id=p.owner_id JOIN project_embeddings pe ON pe.project_id=p.project_id",
    )
    file_rows = psql_rows(
        db_container,
        user,
        dbname,
        "SELECT f.file_id, p.project_name, f.discoverability, u.username, fe.embedding::text "
        "FROM files f JOIN projects p ON p.project_id=f.project_id JOIN users u ON u.user_id=p.owner_id "
        "JOIN file_embeddings fe ON fe.file_id=f.file_id WHERE f.present",
    )
    projects = []
    project_visible = {}
    for pid, name, updated, p_disc, owner, emb in proj_rows:
        # 与 demo 默认评测用户（zhangwei）对齐：hidden 项目仅 owner 可见；
        # （真实语料若用其他账号/授权，请以 live API 结果为准；sweep 仅做阈值趋势参考。）
        visible = p_disc != "hidden" or owner == username
        project_visible[name] = visible
        if visible:
            projects.append({"id": pid, "name": name, "updated": updated, "vec": json.loads(emb)})
    files = []
    for fid, pname, f_disc, owner, emb in file_rows:
        if not project_visible.get(pname, False):
            continue
        if f_disc == "hidden" and owner != username:
            continue
        files.append({"id": fid, "project": pname, "vec": json.loads(emb)})
    texts = [q["query"] for q in queries] + [q["query"] for q in negatives]
    qvecs = embed_via_center(center_container, texts)
    pos_vecs = qvecs[: len(queries)]
    neg_vecs = qvecs[len(queries) :]

    def search(qv: list[float], th: float) -> list[str]:
        best: dict[str, tuple[float, str]] = {}
        for p in projects:
            s = cos(p["vec"], qv)
            if s >= th:
                best[p["name"]] = (max(best.get(p["name"], (s, p["updated"]))[0], s), p["updated"])
        for f in files:
            s = cos(f["vec"], qv)
            if s >= th:
                cur = best.get(f["project"])
                pmeta = next((p for p in projects if p["name"] == f["project"]), None)
                upd = pmeta["updated"] if pmeta else ""
                if cur is None or s > cur[0]:
                    best[f["project"]] = (s, upd)
        # 相关度降序 → updated_at 降序 → 名称升序（与 search 排序一致；离线无 project_id 时用名称兜底）。
        return [n for n, _ in sorted(best.items(), key=lambda kv: (-kv[1][0], kv[1][1], kv[0]))]

    sweep = {}
    for th in thresholds:
        lists = [search(qv, th) for qv in pos_vecs]
        neg_lists = [search(qv, th) for qv in neg_vecs]
        m = compute_metrics(lists, queries, neg_lists)
        m["query_names"] = {q["query"]: names for q, names in zip(queries, lists) if q["query"] in ("招聘数据", "招聘", "回款", "收入", "上线", "FAQ", "预算")}
        sweep[f"{th:.2f}"] = m
    return sweep


def print_metrics(title: str, m: dict, queries: list[dict], top_details: dict[str, list[str]] | None = None) -> None:
    log(f"\n== {title} ==")
    log(
        f"正例 {m['positive']}：Recall@1={pct(m['recall_at_1'])}  Recall@3={pct(m['recall_at_3'])}  Recall@5={pct(m['recall_at_5'])}  "
        f"strict@5={pct(m['strict_recall_at_5'])}  MRR={m['mrr']:.3f}  零结果={pct(m['zero_result_rate'])}  平均返回={m['avg_results']:.2f}"
    )
    cats = "  ".join(f"{k} {v['hit5']}/{v['total']}({pct(v['recall_at_5'])})" for k, v in m["by_category"].items())
    log(f"分类 Recall@5：{cats}")
    neg = m["negative"]
    log(f"反例 {neg['count']}：有命中 {neg['queries_with_hits']} 条，总返回 {neg['total_results']} 条")
    if m["misses"]:
        log("未命中（Recall@5）：")
        for x in m["misses"]:
            log(f"  - [{x['category']}] {x['query']}（期望 {x['expected']}）；实际 top={x['top']}")
    else:
        log("未命中（Recall@5）：无")
    if top_details:
        log("重点查询 top 结果：")
        for q, names in top_details.items():
            log(f"  - {q} → {names[:5]}")


def main(argv: list[str]) -> int:
    ap = argparse.ArgumentParser(description="feedstock 语义检索召回率评测")
    ap.add_argument("--dir", default="", help="演示部署目录（含 deploy.env）；默认自动探测")
    ap.add_argument("--queries", default="", help="查询集 JSON（默认 <root>/tests/semantic-recall/queries-demo.json）")
    ap.add_argument("--threshold", type=float, default=None, help="实测门禁使用的阈值（默认读部署 compose.env 的 SEMANTIC_MIN_SCORE）")
    ap.add_argument("--sweep", default="0.45,0.50,0.52,0.55,0.58,0.60", help="离线阈值扫描列表，逗号分隔；--no-sweep 关闭")
    ap.add_argument("--no-sweep", action="store_true", help="跳过阈值扫描（只跑 live API）")
    ap.add_argument("--min-recall", type=float, default=0.95, help="Recall@5 门禁（默认 0.95）")
    ap.add_argument("--max-negative-hits", type=int, default=2, help="反例允许的有命中条数（默认 2；演示集在 0.50 下为 1）")
    ap.add_argument("--username", default="zhangwei")
    ap.add_argument("--password", default="DemoUser123")
    ap.add_argument("--json-out", default="", help="写出 JSON 报告路径（可选）")
    args = ap.parse_args(argv)

    target = resolve_target(args.dir)
    env = read_env_file(target / "deploy.env")
    compose = read_env_file(target / "app" / "tmp" / "compose.env")
    base = (env.get("WEB_ORIGIN") or f"https://localhost:{env.get('CENTER_PORT') or '8543'}").rstrip("/")
    ca = str(target / "app" / "tmp" / "certs" / "ca.crt")
    threshold = args.threshold
    if threshold is None:
        try:
            threshold = float(compose.get("SEMANTIC_MIN_SCORE") or 0.50)
        except ValueError:
            threshold = 0.50
    qpath = Path(args.queries).resolve() if args.queries else (ROOT / "tests" / "semantic-recall" / "queries-demo.json")
    if not qpath.is_file():
        qpath = target / "app" / "tests" / "semantic-recall" / "queries-demo.json"
    queries, negatives = load_queries(qpath)

    log("feedstock 语义检索召回率评测")
    log(f"部署目录: {target}  版本: {env.get('DEPLOY_REF','?')}@{env.get('DEPLOY_COMMIT','?')[:9]}")
    log(f"查询集: {qpath}（正例 {len(queries)} / 反例 {len(negatives)}）")
    log(f"实测: mode=semantic, threshold={threshold:.2f}, base={base}, user={args.username}")

    try:
        live_metrics, live_lists, _ = run_live(base, ca, queries, negatives, args.username, args.password)
    except Exception as exc:  # noqa: BLE001
        log(f"ERROR: live 语义检索评测失败: {exc}")
        return 2
    details = {}
    for q, names in zip(queries, live_lists):
        if q["query"] in ("招聘数据", "招聘", "回款", "收入", "上线", "FAQ", "预算"):
            details[q["query"]] = names
    print_metrics(f"实测 API（阈值 {threshold:.2f}）", live_metrics, queries, details)

    sweep_metrics = None
    if not args.no_sweep:
        try:
            thresholds = sorted({float(x) for x in args.sweep.split(",") if x.strip()})
            if threshold not in thresholds:
                thresholds.append(threshold)
                thresholds.sort()
            sweep_metrics = run_sweep(target, queries, negatives, thresholds, env, args.username)
            log("\n== 离线阈值扫描（同一向量/匹配/排序逻辑；按当前用户可见性近似）==")
            log(f"{'阈值':>6} {'Recall@1':>9} {'Recall@5':>9} {'MRR':>7} {'零结果':>7} {'平均返回':>8} {'反例命中':>8}")
            for th_key, m in sweep_metrics.items():
                mark = " ← 当前" if abs(float(th_key) - threshold) < 1e-9 else ""
                log(
                    f"{th_key:>6} {pct(m['recall_at_1']):>9} {pct(m['recall_at_5']):>9} {m['mrr']:>7.3f} "
                    f"{pct(m['zero_result_rate']):>7} {m['avg_results']:>8.2f} {m['negative']['queries_with_hits']:>8}{mark}"
                )
            if "招聘数据" in sweep_metrics.get(f"{threshold:.2f}", {}).get("query_names", {}):
                log(f"当前阈值下 `招聘数据` → {sweep_metrics[f'{threshold:.2f}']['query_names']['招聘数据'][:5]}")
        except Exception as exc:  # noqa: BLE001
            log(f"WARN: 阈值扫描跳过（{exc}）")

    recall5 = live_metrics["recall_at_5"]
    neg_hits = live_metrics["negative"]["queries_with_hits"]
    gate_ok = recall5 >= args.min_recall and neg_hits <= args.max_negative_hits
    log("\n== 结论 ==")
    log(f"Recall@5 {pct(recall5)} {'>=' if recall5 >= args.min_recall else '<'} 门禁 {pct(args.min_recall)}；反例命中 {neg_hits} {'<=' if neg_hits <= args.max_negative_hits else '>'} {args.max_negative_hits} → {'PASS' if gate_ok else 'FAIL'}")
    if live_metrics["misses"]:
        log("未命中说明：反例/漏召回请优先用 hybrid/keyword、补充摘要/标签或调整阈值；阈值扫描表可用于权衡召回与返回量。")

    report = {
        "schema_version": "1",
        "generated_at": __import__("datetime").datetime.now(__import__("datetime").timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        "target": str(target),
        "version": f"{env.get('DEPLOY_REF','?')}@{env.get('DEPLOY_COMMIT','?')}",
        "base_url": base,
        "threshold": threshold,
        "query_set": str(qpath),
        "live": live_metrics,
        "live_top_details": details,
        "sweep": sweep_metrics,
        "gate": {"min_recall_at_5": args.min_recall, "max_negative_hits": args.max_negative_hits, "passed": gate_ok},
    }
    if args.json_out:
        outp = Path(args.json_out)
        outp.parent.mkdir(parents=True, exist_ok=True)
        outp.write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
        log(f"报告已写入: {outp}")
    return 0 if gate_ok else 1


if __name__ == "__main__":
    try:
        sys.exit(main(sys.argv[1:]))
    except KeyboardInterrupt:
        sys.exit(130)
