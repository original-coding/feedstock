#!/usr/bin/env python3
"""feedstock 语义召回评测（纯 live API；T22：8 通道加权 RRF）。

评测对象是演示部署（或任意兼容 T22 `/search` 查询参数的部署），**不直连 Docker DB / embedding**：

  1. 复用 `tests/e2e/e2e_common.py` 的登录 + OAuth2 PKCE 流程（默认 zhangwei / DemoUser123）。
  2. 对查询集每条正例/反例调用 `POST /api/v1/search`，带 `search_mode`（默认 semantic）、
     `candidate_k=100&page_size=100`（取满融合候选池）以及可选的 T22 查询参数。
  3. 项目级指标（主）：Recall@1/3/5/10、strict@5、MRR、nDCG@10（expected∪acceptable 二值，
     BEIR 口径）、候选 Recall@100、零结果率、平均返回、反例命中、分类别 Recall@5；
     查询带可选 `expected_files` 时附带文件级参考指标（`matched_files` 可空，**不作门禁**）。
  4. 参数扫描：当前默认（未传查询参数）+ `--sweep` 单因子扫描；每个变体只通过
     `/search` 查询参数覆盖一个参数，其余保持基线/系统默认。
  5. 门禁：默认 Recall@5 ≥ 95% 且反例命中 ≤ 2；退出码 0=通过、1=门禁失败、2=环境/接口失败。

查询集默认 `tests/semantic-recall/queries-demo.json`（演示语料 12 项目 / 29 文件，56 正例 + 4 反例）；
真实语料验收时复制该 JSON 并按同样字段替换/扩充（`expected` 为主要期望项目，`acceptable` 为可接受的
其它项目；Recall@k 以命中 `expected ∪ acceptable` 为准）。

用法：
  cd /home/lightning/work/feedstock-demo && ./demo.sh eval
  python3 scripts/semantic-recall-eval.py --dir /home/lightning/work/feedstock-demo
  python3 scripts/semantic-recall-eval.py --dir <target> --queries <queries.json> --min-recall 0.95 --json-out <report.json>
  python3 scripts/semantic-recall-eval.py --dir <target> --sweep 'rrf_k=2,5,20,60;lexical_weight=0.5,1,2' --no-sweep  # 二选一
  python3 scripts/semantic-recall-eval.py --dir <target> --search-mode hybrid --bootstrap 1000
  python3 scripts/semantic-recall-eval.py --dir <target> --param lexical_weight=2 --param semantic_weight=0.5

只依赖 Python 3 标准库；实测走 HTTPS + 部署 CA。查询参数名称/范围与 T22 `/search` 一致。
"""
from __future__ import annotations

import argparse
import concurrent.futures
import datetime
import json
import math
import os
import random
import sys
import threading
import time
import unicodedata
import urllib.parse
from pathlib import Path

SCRIPT_DIR = Path(__file__).resolve().parent
ROOT = SCRIPT_DIR.parent  # 仓库根（或部署目录的 app/）
sys.path.insert(0, str(ROOT / "tests" / "e2e"))
import e2e_common as ec  # noqa: E402

EXIT_OK = 0
EXIT_GATE = 1
EXIT_ENV = 2

# T22 查询参数（与 /search 校验范围一致；candidate_k 同时作为评测取候选深度）。
# 注意：`top_k` 与评测使用的 `page_size` 互斥，因此不作为评测参数暴露；`--param`/`--sweep` 也不接受 top_k。
QUERY_PARAM_RANGES: dict[str, tuple[type, float, float]] = {
    "candidate_k": (int, 1, 500),
    "rrf_k": (int, 1, 1000),
    "semantic_min_score": (float, 0.0, 1.0),
    "metadata_min_score": (float, 0.0, 1.0),
    "lexical_weight": (float, 0.0, 5.0),
    "metadata_weight": (float, 0.0, 5.0),
    "semantic_weight": (float, 0.0, 5.0),
}

# 设计/系统默认（T22）；实际系统默认以部署为准，评测基线始终“不传参数”。
DESIGN_DEFAULTS: dict[str, int | float] = {
    "candidate_k": 100,
    "rrf_k": 5,
    "semantic_min_score": 0.50,
    "metadata_min_score": 0.58,
    "lexical_weight": 1.0,
    "metadata_weight": 1.0,
    "semantic_weight": 1.0,
}
ENV_KEYS: dict[str, str] = {
    "candidate_k": "CANDIDATE_K",
    "rrf_k": "RRF_K",
    "semantic_min_score": "SEMANTIC_MIN_SCORE",
    "metadata_min_score": "METADATA_MIN_SCORE",
    "lexical_weight": "LEXICAL_WEIGHT",
    "metadata_weight": "METADATA_WEIGHT",
    "semantic_weight": "SEMANTIC_WEIGHT",
}

# 单因子扫描默认：每次只改一个参数，其余保持基线/系统默认。可用 --no-sweep 关闭。
DEFAULT_SWEEP = (
    "rrf_k=2,5,20,60;"
    "lexical_weight=0.5,1,2;"
    "metadata_weight=0.5,1,2;"
    "semantic_weight=0.5,1,2;"
    "semantic_min_score=0.45,0.50,0.55;"
    "metadata_min_score=0.55,0.58,0.62"
)

# 控制台重点展示 top 结果的查询（存在才展示）。
KEY_QUERIES = ("招聘数据", "招聘", "回款", "收入", "上线", "FAQ", "预算", "客户案例")


class EvalEnvError(RuntimeError):
    """环境/接口/参数等前置失败：退出码 2。"""


def log(msg: str = "") -> None:
    print(msg, flush=True)


def err(msg: str) -> None:
    print(f"ERROR: {msg}", file=sys.stderr, flush=True)


def pct(v: float) -> str:
    return f"{v * 100:.1f}%"


def fmt_num(v: object) -> str:
    if isinstance(v, bool):
        return "true" if v else "false"
    if isinstance(v, int):
        return str(v)
    if isinstance(v, float):
        return f"{v:g}"
    return str(v)


def disp_width(s: str) -> int:
    return sum(2 if unicodedata.east_asian_width(ch) in ("W", "F") else 1 for ch in s)


def pad(s: str, width: int) -> str:
    return s + " " * max(0, width - disp_width(s))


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
    if args_dir:
        c = Path(args_dir).expanduser().resolve()
        if not ((c / "deploy.env").is_file() and (c / "app").is_dir()):
            raise EvalEnvError(f"--dir 不是有效演示部署目录（需含 deploy.env 与 app/）: {args_dir}")
        return c
    candidates: list[Path] = []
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
    raise EvalEnvError("未找到演示部署目录：请用 --dir <部署目录>（目录内应有 deploy.env 与 app/）")


def resolve_ca(target: Path) -> Path:
    for p in (
        target / "app" / "tmp" / "certs" / "ca.crt",
        target / "app" / "docker" / "certs" / "test-ca.crt",
        ROOT / "docker" / "certs" / "test-ca.crt",
    ):
        if p.is_file():
            return p
    raise EvalEnvError(f"未找到部署 CA 证书（期望 {target / 'app' / 'tmp' / 'certs' / 'ca.crt'}）")


def resolve_query_path(args_queries: str, target: Path) -> Path:
    if args_queries:
        p = Path(args_queries).expanduser().resolve()
        if not p.is_file():
            raise EvalEnvError(f"查询集不存在: {p}")
        return p
    for p in (ROOT / "tests" / "semantic-recall" / "queries-demo.json", target / "app" / "tests" / "semantic-recall" / "queries-demo.json"):
        if p.is_file():
            return p.resolve()
    raise EvalEnvError("未找到默认查询集 tests/semantic-recall/queries-demo.json；请用 --queries 指定")


def infer_system_defaults(compose: dict[str, str]) -> tuple[dict[str, int | float], dict[str, str]]:
    """从部署 compose.env 推断系统默认参数（仅用于展示/报告；缺失项用设计默认）。"""
    values = dict(DESIGN_DEFAULTS)
    sources: dict[str, str] = {}
    for key, env_key in ENV_KEYS.items():
        raw = (compose.get(env_key) or "").strip()
        if not raw:
            sources[key] = "design-default"
            continue
        try:
            cls, lo, hi = QUERY_PARAM_RANGES[key]
            val: int | float = int(raw) if cls is int else float(raw)
            if lo <= val <= hi:
                values[key] = val
                sources[key] = f"compose.env:{env_key}"
                continue
        except ValueError:
            pass
        sources[key] = f"design-default (invalid {env_key}={raw!r})"
    return values, sources


def load_query_set(path: Path) -> tuple[dict, list[dict], list[dict]]:
    try:
        data = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, json.JSONDecodeError) as exc:
        raise EvalEnvError(f"读取查询集失败 {path}: {exc}") from exc
    if not isinstance(data, dict):
        raise EvalEnvError(f"查询集格式错误（顶层应为对象）: {path}")
    queries = data.get("queries") or []
    negatives = data.get("negative_queries") or []
    if not isinstance(queries, list) or not queries:
        raise EvalEnvError(f"查询集为空（queries）: {path}")
    if not isinstance(negatives, list):
        raise EvalEnvError(f"查询集格式错误（negative_queries 应为数组）: {path}")
    for i, q in enumerate(queries):
        label = f"queries[{i}]"
        if not isinstance(q, dict) or not str(q.get("query") or "").strip():
            raise EvalEnvError(f"查询集条目缺少 query: {label}")
        exp = q.get("expected")
        if not isinstance(exp, list) or not exp or not all(isinstance(x, str) and x.strip() for x in exp):
            raise EvalEnvError(f"查询集条目 expected 应为非空项目名数组: {label} ({q.get('query')!r})")
        for field in ("acceptable", "expected_files"):
            val = q.get(field, [])
            if not isinstance(val, list) or not all(isinstance(x, str) and x.strip() for x in val):
                raise EvalEnvError(f"查询集条目 {field} 应为字符串数组: {label} ({q.get('query')!r})")
    for i, q in enumerate(negatives):
        if not isinstance(q, dict) or not str(q.get("query") or "").strip():
            raise EvalEnvError(f"反例条目缺少 query: negative_queries[{i}]")
    return data, queries, negatives


def parse_param_value(name: str, raw: str, origin: str) -> int | float:
    if name not in QUERY_PARAM_RANGES:
        allowed = ", ".join(QUERY_PARAM_RANGES)
        raise EvalEnvError(f"{origin} 不支持参数 {name!r}（可用: {allowed}）")
    cls, lo, hi = QUERY_PARAM_RANGES[name]
    text = raw.strip()
    try:
        if cls is int:
            if not text or any(ch not in "+-0123456789" for ch in text) or text in ("+", "-"):
                raise ValueError
            val: int | float = int(text)
        else:
            val = float(text)
            if math.isnan(val) or math.isinf(val):
                raise ValueError
    except ValueError as exc:
        raise EvalEnvError(f"{origin} 参数 {name} 的值非法: {raw!r}") from exc
    if not (lo <= val <= hi):
        raise EvalEnvError(f"{origin} 参数 {name}={fmt_num(val)} 超出范围 [{fmt_num(lo)}, {fmt_num(hi)}]")
    return val


def parse_baseline_overrides(args: argparse.Namespace) -> dict[str, int | float]:
    overrides: dict[str, int | float] = {}
    if args.threshold is not None:
        # 兼容旧参数：等价于 --param semantic_min_score=<值>（后续 --param 可覆盖）。
        if not (0.0 <= args.threshold <= 1.0):
            raise EvalEnvError(f"--threshold 超出范围 [0, 1]: {args.threshold}")
        overrides["semantic_min_score"] = float(args.threshold)
    for raw in args.param or []:
        if "=" not in raw:
            raise EvalEnvError(f"--param 需要 key=value 形式: {raw!r}")
        name, value = raw.split("=", 1)
        overrides[name.strip()] = parse_param_value(name.strip(), value, "--param")
    return overrides


def build_request_params(args: argparse.Namespace, overrides: dict[str, int | float]) -> dict[str, object]:
    """构造基线请求参数：固定 search_mode + 评测取候选深度；其余仅显式覆盖时传入（缺省=系统默认）。"""
    params: dict[str, object] = {
        "search_mode": args.search_mode,
        "candidate_k": int(overrides.get("candidate_k", args.candidate_k)),
        "page_size": args.page_size,
    }
    for key in QUERY_PARAM_RANGES:
        if key == "candidate_k" or key not in overrides:
            continue
        params[key] = overrides[key]
    return params


def parse_sweep_spec(spec: str, baseline_params: dict[str, object]) -> list[dict]:
    """解析 `--sweep` 为单因子变体列表。

    格式：`name=v1,v2;name2=v1,v2`（; 分隔参数，, 分隔取值）。兼容旧写法：裸逗号数值列表
    视为 `semantic_min_score=...`。每个变体基于基线参数，只覆盖一个参数。
    """
    spec = spec.strip()
    if not spec:
        return []
    parts = [p.strip() for p in spec.split(";") if p.strip()]
    if len(parts) == 1 and "=" not in parts[0]:
        tokens = [t.strip() for t in parts[0].split(",") if t.strip()]
        try:
            floats = [float(t) for t in tokens]
        except ValueError as exc:
            raise EvalEnvError(f"--sweep 需要 name=v1,v2;name2=v1,v2 形式（或旧写法数值列表）: {spec!r}") from exc
        if not tokens or any(math.isnan(v) or math.isinf(v) for v in floats):
            raise EvalEnvError(f"--sweep 数值列表非法: {spec!r}")
        parts = ["semantic_min_score=" + ",".join(tokens)]

    variants: list[dict] = []
    seen: set[tuple[str, int | float]] = set()
    for part in parts:
        if "=" not in part:
            raise EvalEnvError(f"--sweep 参数段缺少 '=': {part!r}（格式 name=v1,v2;name2=v1,v2）")
        name, raw_values = part.split("=", 1)
        name = name.strip()
        raw_list = [v.strip() for v in raw_values.split(",") if v.strip()]
        if not raw_list:
            raise EvalEnvError(f"--sweep 参数 {name!r} 没有取值")
        for raw in raw_list:
            value = parse_param_value(name, raw, "--sweep")
            if (name, value) in seen:
                continue
            seen.add((name, value))
            params = dict(baseline_params)
            params[name] = value
            variants.append(
                {
                    "param": name,
                    "value": value,
                    "label": f"{name}={fmt_num(value)}",
                    "params": params,
                }
            )
    return variants


def login_api(base: str, origin: str, ca: str, username: str, password: str) -> tuple[str, str]:
    """登录并换 OAuth access token（不创建 PAT，不修改账号状态）；返回 (access_token, display_name)。"""
    session = ec.Client(base, origin, ca, name=f"{username}-login")
    r = session.call("POST", "/auth/login", json_body={"username": username, "password": password}, origin=True)
    if r.status != 200:
        raise EvalEnvError(f"登录失败（用户 {username}）: HTTP {r.status} code={r.code}")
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
        raise EvalEnvError(f"OAuth authorize 失败: HTTP {ar.status} code={ar.code}")
    loc = ar.headers.get("Location", "")
    code = (urllib.parse.parse_qs(urllib.parse.urlparse(loc).query).get("code") or [""])[0]
    if not code:
        raise EvalEnvError("OAuth authorize 未返回 code")
    tr = session.call(
        "POST",
        "/oauth/token",
        form={
            "grant_type": "authorization_code",
            "code": code,
            "client_id": "feedstock-web",
            "redirect_uri": redirect_uri,
            "code_verifier": verifier,
        },
    )
    if tr.status != 200 or not (tr.data or {}).get("access_token"):
        raise EvalEnvError(f"OAuth token 失败: HTTP {tr.status} code={tr.code}")
    token = str(tr.data["access_token"])
    client = ec.Client(base, origin, ca, name=f"{username}-access")
    client.set_bearer(token)
    me = client.call("POST", "/auth/me")
    if me.status != 200:
        raise EvalEnvError(f"access token /auth/me 失败: HTTP {me.status} code={me.code}")
    display = str((me.data or {}).get("display_name") or username)
    return token, display


class SearchError(RuntimeError):
    def __init__(self, query: str, params: dict, status: int, code: object = None, request_id: object = None):
        self.query = query
        self.params = params
        self.status = status
        self.code = code
        self.request_id = request_id
        super().__init__(
            f"检索失败 query={query!r} params={format_params(params)}: HTTP {status}"
            + (f" code={code}" if code else "")
            + (f" request_id={request_id}" if request_id else "")
        )


class Searcher:
    """/search 调用器：每个线程复用独立 Client（Bearer 只读），支持并发评测。"""

    def __init__(self, base: str, ca: str, token: str, timeout: float = 60.0):
        self.base = base
        self.ca = ca
        self.token = token
        self.timeout = timeout
        self._local = threading.local()

    def _client(self) -> ec.Client:
        c = getattr(self._local, "client", None)
        if c is None:
            c = ec.Client(self.base, self.base, self.ca, name="recall-eval")
            c.set_bearer(self.token)
            self._local.client = c
        return c

    def search(self, query: str, params: dict) -> list[dict]:
        q: dict[str, object] = {"q": query}
        q.update(params)
        r = self._client().call("POST", "/search", query=q, timeout=self.timeout)
        if r.status != 200:
            raise SearchError(query, params, r.status, r.code, r.request_id)
        items = (r.data or {}).get("items")
        return items if isinstance(items, list) else []


def run_queries(
    searcher: Searcher, queries: list[dict], negatives: list[dict], params: dict, concurrency: int
) -> tuple[list[list[dict]], list[list[dict]]]:
    tasks = [(q["query"], "正例") for q in queries] + [(q["query"], "反例") for q in negatives]

    def work(task: tuple[str, str]) -> list[dict]:
        text, _kind = task
        return searcher.search(text, params)

    if concurrency <= 1:
        results = [work(t) for t in tasks]
    else:
        with concurrent.futures.ThreadPoolExecutor(max_workers=concurrency) as ex:
            results = list(ex.map(work, tasks))
    return results[: len(queries)], results[len(queries) :]


def relevant_set(q: dict) -> set[str]:
    return set(q.get("expected") or []) | set(q.get("acceptable") or [])


def ndcg_at_10(names: list[str], rel: set[str]) -> float:
    """BEIR 口径二值 nDCG@10：相关 = expected ∪ acceptable。"""
    dcg = sum(1.0 / math.log2(i + 2) for i, nm in enumerate(names[:10]) if nm in rel)
    idcg = sum(1.0 / math.log2(i + 2) for i in range(min(len(rel), 10)))
    return dcg / idcg if idcg > 0 else 0.0


def compute_metrics(
    pos_items: list[list[dict]], neg_items: list[list[dict]], queries: list[dict], negatives: list[dict], candidate_depth: int
) -> tuple[dict, list[dict]]:
    """计算项目级指标（+ 可选文件级参考指标）；返回 (metrics, per_query)。"""
    per_query: list[dict] = []
    for idx, (q, items) in enumerate(zip(queries, pos_items)):
        names = [str(it.get("project_name") or "") for it in items]
        matched_paths: list[str] = []
        for it in items:
            for mf in it.get("matched_files") or []:
                if isinstance(mf, dict) and mf.get("path"):
                    matched_paths.append(str(mf["path"]))
        rel = relevant_set(q)
        expected = set(q.get("expected") or [])
        rank = next((i + 1 for i, nm in enumerate(names) if nm in rel), None)
        expected_files = list(q.get("expected_files") or [])
        file_rank = None
        if expected_files:
            fset = set(expected_files)
            file_rank = next((i + 1 for i, p in enumerate(matched_paths) if p in fset), None)
        per_query.append(
            {
                "id": q.get("id") or f"q-{idx + 1}",
                "category": q.get("category") or "-",
                "query": q["query"],
                "expected": list(q.get("expected") or []),
                "acceptable": list(q.get("acceptable") or []),
                "expected_files": expected_files,
                "rank": rank,
                "returned": len(names),
                "recall_at_1": rank is not None and rank <= 1,
                "recall_at_3": rank is not None and rank <= 3,
                "recall_at_5": rank is not None and rank <= 5,
                "recall_at_10": rank is not None and rank <= 10,
                "strict_hit_at_5": any(nm in expected for nm in names[:5]),
                "candidate_hit": any(nm in rel for nm in names[:100]),
                "mrr": (1.0 / rank) if rank else 0.0,
                "ndcg_at_10": ndcg_at_10(names, rel),
                "file_rank": file_rank,
                "top": names[:10],
                "matched_paths": matched_paths,
            }
        )

    n = len(queries)
    neg_details: list[dict] = []
    for q, items in zip(negatives, neg_items):
        names = [str(it.get("project_name") or "") for it in items]
        if names:
            neg_details.append({"id": q.get("id"), "query": q["query"], "returned": names[:10], "returned_count": len(names)})

    by_cat: dict[str, list[int]] = {}
    for pq in per_query:
        cat = pq["category"]
        by_cat.setdefault(cat, [0, 0, 0])  # [hit5, total, hit1]
        by_cat[cat][1] += 1
        if pq["recall_at_5"]:
            by_cat[cat][0] += 1
        if pq["recall_at_1"]:
            by_cat[cat][2] += 1

    misses = [
        {
            "id": pq["id"],
            "category": pq["category"],
            "query": pq["query"],
            "expected": pq["expected"],
            "acceptable": pq["acceptable"],
            "top": pq["top"][:5],
        }
        for pq in per_query
        if not pq["recall_at_5"]
    ]

    # 可选文件级参考指标：以返回项目顺序展开 matched_files；matched_files 可空，不作门禁。
    annotated = [pq for pq in per_query if pq["expected_files"]]
    file_level = None
    if annotated:
        file_misses = []
        fhit5 = fhit10 = 0
        fmrr = 0.0
        for pq in annotated:
            fset = set(pq["expected_files"])
            first = next((i + 1 for i, p in enumerate(pq["matched_paths"]) if p in fset), None)
            if first is not None and first <= 5:
                fhit5 += 1
            if first is not None and first <= 10:
                fhit10 += 1
            if first is not None:
                fmrr += 1.0 / first
            else:
                file_misses.append(
                    {
                        "id": pq["id"],
                        "query": pq["query"],
                        "expected_files": pq["expected_files"],
                        "matched_files_top": pq["matched_paths"][:5],
                    }
                )
        file_level = {
            "annotated_queries": len(annotated),
            "recall_at_5": fhit5 / len(annotated),
            "recall_at_10": fhit10 / len(annotated),
            "mrr": fmrr / len(annotated),
            "misses": file_misses,
            "note": "可选参考指标，不作门禁；matched_files 可空（项目级命中即可）",
        }

    metrics = {
        "positive": n,
        "recall_at_1": sum(1 for p in per_query if p["recall_at_1"]) / n if n else 0.0,
        "recall_at_3": sum(1 for p in per_query if p["recall_at_3"]) / n if n else 0.0,
        "recall_at_5": sum(1 for p in per_query if p["recall_at_5"]) / n if n else 0.0,
        "recall_at_10": sum(1 for p in per_query if p["recall_at_10"]) / n if n else 0.0,
        "strict_recall_at_5": sum(1 for p in per_query if p["strict_hit_at_5"]) / n if n else 0.0,
        "mrr": sum(p["mrr"] for p in per_query) / n if n else 0.0,
        "ndcg_at_10": sum(p["ndcg_at_10"] for p in per_query) / n if n else 0.0,
        "candidate_recall_at_100": sum(1 for p in per_query if p["candidate_hit"]) / n if n else 0.0,
        "candidate_recall_depth": candidate_depth,
        "zero_result_rate": sum(1 for p in per_query if p["returned"] == 0) / n if n else 0.0,
        "avg_results": sum(p["returned"] for p in per_query) / n if n else 0.0,
        "by_category": {
            k: {
                "hit5": v[0],
                "hit1": v[2],
                "total": v[1],
                "recall_at_5": (v[0] / v[1] if v[1] else 0.0),
                "recall_at_1": (v[2] / v[1] if v[1] else 0.0),
            }
            for k, v in sorted(by_cat.items())
        },
        "negative": {
            "count": len(negatives),
            "queries_with_hits": len(neg_details),
            "total_results": sum(d["returned_count"] for d in neg_details),
            "hits": neg_details,
        },
        "misses": misses,
        "file_level": file_level,
    }
    return metrics, per_query


def _percentile(sorted_vals: list[float], p: float) -> float:
    if not sorted_vals:
        return 0.0
    k = (len(sorted_vals) - 1) * p
    f = math.floor(k)
    c = math.ceil(k)
    if f == c:
        return sorted_vals[int(k)]
    return sorted_vals[f] + (sorted_vals[c] - sorted_vals[f]) * (k - f)


def bootstrap_ci(per_query: list[dict], samples: int, seed: int) -> dict[str, list[float]] | None:
    """对主指标做 bootstrap 95% CI（有放回重采样正例；holdout 报告用）。"""
    if samples <= 0 or not per_query:
        return None
    n = len(per_query)
    rng = random.Random(seed)
    fields = {
        "recall_at_5": lambda p: 1.0 if p["recall_at_5"] else 0.0,
        "strict_recall_at_5": lambda p: 1.0 if p["strict_hit_at_5"] else 0.0,
        "mrr": lambda p: p["mrr"],
        "ndcg_at_10": lambda p: p["ndcg_at_10"],
        "candidate_recall_at_100": lambda p: 1.0 if p["candidate_hit"] else 0.0,
    }
    buckets: dict[str, list[float]] = {k: [] for k in fields}
    for _ in range(samples):
        idx = [rng.randrange(n) for _ in range(n)]
        for key, fn in fields.items():
            buckets[key].append(sum(fn(per_query[i]) for i in idx) / n)
    out: dict[str, list[float]] = {}
    for key, vals in buckets.items():
        vals.sort()
        out[key] = [round(_percentile(vals, 0.025), 4), round(_percentile(vals, 0.975), 4)]
    return out


def pick_top_details(per_query: list[dict]) -> dict[str, list[str]]:
    out: dict[str, list[str]] = {}
    for pq in per_query:
        if pq["query"] in KEY_QUERIES:
            out[pq["query"]] = pq["top"][:5]
    return out


def format_params(params: dict) -> str:
    order = (
        "search_mode",
        "candidate_k",
        "page_size",
        "top_k",
        "rrf_k",
        "semantic_min_score",
        "metadata_min_score",
        "lexical_weight",
        "metadata_weight",
        "semantic_weight",
    )
    parts = []
    for key in order:
        if key in params:
            parts.append(f"{key}={fmt_num(params[key])}")
    for key in params:
        if key not in order:
            parts.append(f"{key}={fmt_num(params[key])}")
    return ", ".join(parts)


def evaluate_variant(
    searcher: Searcher,
    queries: list[dict],
    negatives: list[dict],
    params: dict,
    concurrency: int,
    bootstrap_samples: int,
    bootstrap_seed: int,
) -> dict:
    t0 = time.time()
    pos_items, neg_items = run_queries(searcher, queries, negatives, params, concurrency)
    depth = min(100, int(params.get("candidate_k", 100)), int(params.get("page_size", 100)))
    metrics, per_query = compute_metrics(pos_items, neg_items, queries, negatives, depth)
    ci = bootstrap_ci(per_query, bootstrap_samples, bootstrap_seed)
    return {
        "metrics": metrics,
        "per_query": per_query,
        "ci95": ci,
        "elapsed_s": round(time.time() - t0, 2),
    }


def print_metrics(
    title: str,
    m: dict,
    per_query: list[dict],
    top_details: dict[str, list[str]] | None = None,
    ci: dict[str, list[float]] | None = None,
    bootstrap_samples: int = 0,
    bootstrap_seed: int = 0,
) -> None:
    log(f"\n== {title} ==")
    depth = m.get("candidate_recall_depth", 100)
    cand_label = "候选Recall@100" if depth >= 100 else f"候选Recall@{depth}"
    log(
        f"正例 {m['positive']}：Recall@1={pct(m['recall_at_1'])}  Recall@3={pct(m['recall_at_3'])}  "
        f"Recall@5={pct(m['recall_at_5'])}  Recall@10={pct(m['recall_at_10'])}  strict@5={pct(m['strict_recall_at_5'])}"
    )
    log(
        f"MRR={m['mrr']:.3f}  nDCG@10={m['ndcg_at_10']:.4f}  {cand_label}={pct(m['candidate_recall_at_100'])}  "
        f"零结果率={pct(m['zero_result_rate'])}  平均返回={m['avg_results']:.2f}"
    )
    neg = m["negative"]
    log(f"反例 {neg['count']}：有命中 {neg['queries_with_hits']} 条，总返回 {neg['total_results']} 条")
    if ci:
        log(
            f"95% CI（bootstrap {bootstrap_samples}，seed={bootstrap_seed}）："
            f"Recall@5 {pct(ci['recall_at_5'][0])}–{pct(ci['recall_at_5'][1])}；"
            f"MRR {ci['mrr'][0]:.3f}–{ci['mrr'][1]:.3f}；"
            f"nDCG@10 {ci['ndcg_at_10'][0]:.4f}–{ci['ndcg_at_10'][1]:.4f}；"
            f"候选R@100 {pct(ci['candidate_recall_at_100'][0])}–{pct(ci['candidate_recall_at_100'][1])}"
        )
    cats = "  ".join(
        f"{k} {v['hit5']}/{v['total']}({pct(v['recall_at_5'])})" for k, v in m["by_category"].items()
    )
    log(f"分类 Recall@5：{cats}")
    fl = m.get("file_level")
    if fl:
        log(
            f"文件级（可选参考、不作门禁；{fl['annotated_queries']} 条 expected_files 标注）："
            f"file Recall@5={pct(fl['recall_at_5'])}  file Recall@10={pct(fl['recall_at_10'])}  file MRR={fl['mrr']:.3f}"
        )
    if m["misses"]:
        log("未命中（Recall@5）：")
        for x in m["misses"]:
            log(f"  - [{x['category']}] {x['query']}（期望 {x['expected']}；可接受 {x['acceptable']}）；实际 top={x['top']}")
    else:
        log("未命中（Recall@5）：无")
    if neg["hits"]:
        log("反例命中：")
        for h in neg["hits"]:
            log(f"  - [{h['id']}] {h['query']} → {h['returned'][:5]}")
    if fl and fl["misses"]:
        log("文件级未命中（参考）：")
        for x in fl["misses"]:
            log(f"  - [{x['id']}] {x['query']}（期望文件 {x['expected_files']}）；实际 matched_files top={x['matched_files_top']}")
    if top_details:
        log("重点查询 top 结果：")
        for q, names in top_details.items():
            log(f"  - {q} → {names}")


def print_sweep_table(baseline_label: str, baseline_metrics: dict, rows: list[dict]) -> None:
    headers = ["参数", "取值", "R@1", "R@5", "R@10", "strict@5", "MRR", "nDCG@10", "候选R@100", "零结果", "平均返回", "反例"]

    def cells(label: str, value: str, m: dict) -> list[str]:
        neg = m["negative"]
        depth = m.get("candidate_recall_depth", 100)
        cand = pct(m["candidate_recall_at_100"]) if depth >= 100 else f"{pct(m['candidate_recall_at_100'])}@{depth}"
        return [
            label,
            value,
            pct(m["recall_at_1"]),
            pct(m["recall_at_5"]),
            pct(m["recall_at_10"]),
            pct(m["strict_recall_at_5"]),
            f"{m['mrr']:.3f}",
            f"{m['ndcg_at_10']:.4f}",
            cand,
            pct(m["zero_result_rate"]),
            f"{m['avg_results']:.2f}",
            f"{neg['queries_with_hits']}/{neg['count']}",
        ]

    table = [cells(baseline_label, "-", baseline_metrics)]
    for row in rows:
        table.append(cells(row["param"], fmt_num(row["value"]), row["metrics"]))
    widths = [max(disp_width(r[i]) for r in [headers] + table) for i in range(len(headers))]
    fmt_row = lambda r: "  ".join(pad(c, widths[i]) for i, c in enumerate(r)).rstrip()  # noqa: E731
    log(fmt_row(headers))
    log("  ".join("-" * w for w in widths))
    for r in table:
        log(fmt_row(r))


def build_report(
    args: argparse.Namespace,
    target: Path,
    base: str,
    env: dict[str, str],
    query_path: Path,
    query_meta: dict,
    queries: list[dict],
    negatives: list[dict],
    request_params: dict,
    overrides: dict,
    system_defaults: dict,
    system_default_sources: dict,
    baseline: dict,
    sweep_rows: list[dict] | None,
    baseline_label: str,
    gate_ok: bool,
) -> dict:
    generated_at = datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
    return {
        "schema_version": "2",
        "tool": "scripts/semantic-recall-eval.py",
        "generated_at": generated_at,
        "target": str(target),
        "version": f"{env.get('DEPLOY_REF', '?')}@{env.get('DEPLOY_COMMIT', '?')}",
        "base_url": base,
        "query_set": str(query_path),
        "query_set_name": query_meta.get("name"),
        "counts": {"positive": len(queries), "negative": len(negatives), "file_annotated": sum(1 for q in queries if q.get("expected_files"))},
        "search_mode": args.search_mode,
        "fetch": {"candidate_k": request_params.get("candidate_k"), "page_size": request_params.get("page_size")},
        "system_defaults": system_defaults,
        "system_defaults_source": system_default_sources,
        "baseline": {
            "label": baseline_label,
            "params": request_params,
            "overrides": overrides,
            "metrics": baseline["metrics"],
            "ci95": baseline["ci95"],
            "top_details": pick_top_details(baseline["per_query"]),
            "details": baseline["per_query"],
            "elapsed_s": baseline["elapsed_s"],
        },
        "sweep": (
            {
                "strategy": "one-factor-at-a-time",
                "spec": args.sweep_spec,
                "rows": sweep_rows,
            }
            if sweep_rows is not None
            else None
        ),
        "bootstrap": ({"samples": args.bootstrap, "seed": args.bootstrap_seed} if args.bootstrap > 0 else None),
        "gate": {
            "min_recall_at_5": args.min_recall,
            "max_negative_hits": args.max_negative_hits,
            "recall_at_5": baseline["metrics"]["recall_at_5"],
            "negative_hits": baseline["metrics"]["negative"]["queries_with_hits"],
            "passed": gate_ok,
        },
        "notes": [
            "项目级 Recall 为主；Recall@k 以命中 expected ∪ acceptable 为准，strict@5 只认 expected。",
            "nDCG@10 为 BEIR 口径二值相关（expected ∪ acceptable）；MRR 取候选全列表中首个命中的倒数名次。",
            "候选 Recall@100 来自 candidate_k=100&page_size=100 的融合候选池；候选深度不足时以实际深度标注。",
            "expected_files 仅在查询集提供时计算文件级参考指标，不作门禁；matched_files 可空（项目级命中即可）。",
            "参数扫描为单因子扫描：每个变体只覆盖一个查询参数，其余保持基线/系统默认；全部通过 /search 查询参数传递。",
        ],
    }


def build_arg_parser() -> argparse.ArgumentParser:
    ap = argparse.ArgumentParser(
        description="feedstock 语义召回评测（纯 live API；T22 8 通道加权 RRF）",
        formatter_class=argparse.RawDescriptionHelpFormatter,
    )
    ap.add_argument("--dir", default="", help="演示部署目录（含 deploy.env 与 app/）；默认自动探测")
    ap.add_argument("--queries", default="", help="查询集 JSON（默认 <root>/tests/semantic-recall/queries-demo.json）")
    ap.add_argument("--search-mode", choices=("semantic", "hybrid", "keyword"), default="semantic", help="检索模式（默认 semantic）")
    ap.add_argument("--candidate-k", type=int, default=100, help="评测取候选深度，作为 candidate_k 传给 /search（默认 100）")
    ap.add_argument("--page-size", type=int, default=100, help="取候选分页大小（默认 100；与 candidate_k 共同决定候选 Recall@100 深度）")
    ap.add_argument("--param", action="append", default=[], metavar="KEY=VALUE", help="基线查询参数覆盖（可重复；如 metadata_weight=1.5）")
    ap.add_argument("--threshold", type=float, default=None, help="兼容旧参数：等价于 --param semantic_min_score=<值>")
    ap.add_argument("--min-recall", type=float, default=0.95, help="Recall@5 门禁（默认 0.95）")
    ap.add_argument("--max-negative-hits", type=int, default=2, help="反例允许的有命中条数（默认 2）")
    ap.add_argument(
        "--sweep",
        default=None,
        help="单因子参数扫描，格式 name=v1,v2;name2=v1,v2（如 'rrf_k=2,5,20,60;lexical_weight=0.5,1,2'）；默认扫描若干权重/k/floor",
    )
    ap.add_argument("--no-sweep", action="store_true", help="跳过参数扫描（只跑当前默认基线）")
    ap.add_argument("--bootstrap", type=int, default=0, help="bootstrap 重采样次数（默认 0=关闭；真实语料 holdout 建议 1000）")
    ap.add_argument("--bootstrap-seed", type=int, default=42, help="bootstrap 随机种子（默认 42）")
    ap.add_argument("--concurrency", type=int, default=4, help="并发请求数（默认 4；1=串行）")
    ap.add_argument("--timeout", type=float, default=60.0, help="单次请求超时秒数（默认 60）")
    ap.add_argument("--username", default="zhangwei", help="评测账号（默认 zhangwei）")
    ap.add_argument("--password", default="DemoUser123", help="评测账号密码（默认 DemoUser123）")
    ap.add_argument("--json-out", default="", help="写出 JSON 报告路径（可选）")
    return ap


def validate_args(args: argparse.Namespace) -> None:
    if not (1 <= args.candidate_k <= 500):
        raise EvalEnvError(f"--candidate-k 超出范围 [1, 500]: {args.candidate_k}")
    if not (1 <= args.page_size <= 200):
        raise EvalEnvError(f"--page-size 超出范围 [1, 200]: {args.page_size}")
    if not (0.0 <= args.min_recall <= 1.0):
        raise EvalEnvError(f"--min-recall 超出范围 [0, 1]: {args.min_recall}")
    if args.max_negative_hits < 0:
        raise EvalEnvError(f"--max-negative-hits 不能为负: {args.max_negative_hits}")
    if args.bootstrap < 0:
        raise EvalEnvError(f"--bootstrap 不能为负: {args.bootstrap}")
    if args.concurrency < 1:
        raise EvalEnvError(f"--concurrency 至少为 1: {args.concurrency}")
    if args.timeout <= 0:
        raise EvalEnvError(f"--timeout 必须为正数: {args.timeout}")


def main(argv: list[str]) -> int:
    ap = build_arg_parser()
    args = ap.parse_args(argv)
    try:
        validate_args(args)
        overrides = parse_baseline_overrides(args)
        target = resolve_target(args.dir)
        env = read_env_file(target / "deploy.env")
        compose = read_env_file(target / "app" / "tmp" / "compose.env")
        base = (env.get("WEB_ORIGIN") or f"https://localhost:{env.get('CENTER_PORT') or '8543'}").rstrip("/")
        ca = str(resolve_ca(target))
        query_path = resolve_query_path(args.queries, target)
        query_meta, queries, negatives = load_query_set(query_path)
        request_params = build_request_params(args, overrides)
        system_defaults, system_default_sources = infer_system_defaults(compose)
        baseline_label = "当前默认" if not overrides else "基线（自定义查询参数）"

        if args.no_sweep:
            sweep_spec = ""
            variants: list[dict] = []
        else:
            sweep_spec = DEFAULT_SWEEP if args.sweep is None else args.sweep
            variants = parse_sweep_spec(sweep_spec, request_params)
        args.sweep_spec = sweep_spec

        log("feedstock 语义召回评测（T22：8 通道加权 RRF；纯 live API）")
        log(f"部署目录: {target}  版本: {env.get('DEPLOY_REF', '?')}@{env.get('DEPLOY_COMMIT', '?')}")
        log(f"查询集: {query_path}（正例 {len(queries)} / 反例 {len(negatives)}；文件级可选标注 {sum(1 for q in queries if q.get('expected_files'))} 条）")
        log(f"检索模式: {args.search_mode}；取候选: candidate_k={request_params['candidate_k']}, page_size={request_params['page_size']}；并发: {args.concurrency}")
        log(f"系统默认（未传查询参数；据 compose.env 推断，缺失用设计默认）: {format_params({k: v for k, v in system_defaults.items() if k != 'candidate_k'})}")
        if request_params["candidate_k"] != 100 or args.page_size < 100:
            log(
                f"WARN: 候选 Recall@100 要求 candidate_k>=100 且 page_size>=100；当前取候选深度为 "
                f"{min(100, int(request_params['candidate_k']), args.page_size)}。"
            )

        token, display = login_api(base, base, ca, args.username, args.password)
        searcher = Searcher(base, ca, token, timeout=args.timeout)

        total = 1 + len(variants)
        log(f"\n[1/{total}] {baseline_label}（{format_params(request_params)}）...")
        baseline = evaluate_variant(searcher, queries, negatives, request_params, args.concurrency, args.bootstrap, args.bootstrap_seed)
        log(f"  完成，用时 {baseline['elapsed_s']}s")
        print_metrics(
            f"{baseline_label}（用户 {args.username}/{display}；请求参数: {format_params(request_params)}）",
            baseline["metrics"],
            baseline["per_query"],
            pick_top_details(baseline["per_query"]),
            ci=baseline["ci95"],
            bootstrap_samples=args.bootstrap,
            bootstrap_seed=args.bootstrap_seed,
        )

        sweep_rows: list[dict] | None = None
        if variants:
            log(f"\n== 参数扫描（单因子；每次只改一个参数，其余保持基线/系统默认；共 {len(variants)} 个变体）==")
            if sweep_spec and "=" not in sweep_spec:
                log("（旧写法数值列表已按 semantic_min_score=... 处理）")
            sweep_rows = []
            for i, variant in enumerate(variants, start=2):
                log(f"[{i}/{total}] {variant['label']}（{format_params(variant['params'])}）...")
                res = evaluate_variant(
                    searcher, queries, negatives, variant["params"], args.concurrency, args.bootstrap, args.bootstrap_seed
                )
                log(f"  完成，用时 {res['elapsed_s']}s")
                sweep_rows.append(
                    {
                        "param": variant["param"],
                        "value": variant["value"],
                        "label": variant["label"],
                        "params": variant["params"],
                        "metrics": res["metrics"],
                        "ci95": res["ci95"],
                        "elapsed_s": res["elapsed_s"],
                    }
                )
            print_sweep_table(baseline_label, baseline["metrics"], sweep_rows)
            if args.bootstrap > 0:
                log("（各变体 95% CI 见 --json-out 报告中 sweep.rows[].ci95）")

        recall5 = baseline["metrics"]["recall_at_5"]
        neg_hits = baseline["metrics"]["negative"]["queries_with_hits"]
        gate_ok = recall5 >= args.min_recall - 1e-9 and neg_hits <= args.max_negative_hits
        log("\n== 结论 ==")
        log(
            f"Recall@5 {pct(recall5)} {'>=' if recall5 >= args.min_recall - 1e-9 else '<'} 门禁 {pct(args.min_recall)}；"
            f"反例命中 {neg_hits} {'<=' if neg_hits <= args.max_negative_hits else '>'} {args.max_negative_hits} "
            f"→ {'PASS' if gate_ok else 'FAIL'}"
        )
        if baseline["metrics"]["misses"]:
            log("未命中说明：优先检查期望/可接受标注、摘要/标签/路径覆盖，或通过 --param/--sweep 调整权重、RRF k 与向量下限。")

        report = build_report(
            args,
            target,
            base,
            env,
            query_path,
            query_meta,
            queries,
            negatives,
            request_params,
            overrides,
            system_defaults,
            system_default_sources,
            baseline,
            sweep_rows,
            baseline_label,
            gate_ok,
        )
        # 报告中的 sweep.spec 使用实际生效的 spec（默认值也写入）。
        if args.no_sweep:
            report["sweep"] = None
        elif report.get("sweep") is not None:
            report["sweep"]["spec"] = sweep_spec
        if args.json_out:
            outp = Path(args.json_out).expanduser()
            outp.parent.mkdir(parents=True, exist_ok=True)
            outp.write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
            log(f"报告已写入: {outp}")
        return EXIT_OK if gate_ok else EXIT_GATE
    except EvalEnvError as exc:
        err(str(exc))
        return EXIT_ENV
    except SearchError as exc:
        err(str(exc))
        return EXIT_ENV
    except KeyboardInterrupt:
        err("评测被中断")
        return 130
    except Exception as exc:  # noqa: BLE001 - 环境/网络等意外失败统一按退出码 2 处理
        if os.environ.get("EVAL_DEBUG"):
            raise
        err(f"评测失败: {type(exc).__name__}: {exc}")
        return EXIT_ENV


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
