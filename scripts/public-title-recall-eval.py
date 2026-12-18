#!/usr/bin/env python3
"""公开数据集补充验证：BEIR/NFCorpus（标题=元数据，正文=摘要）多路召回。

用途：在带 title + 正文的公开数据上验证“元数据优先 + 摘要语义 + 词法”的 RRF 设计
（title≈描述符名称/元数据，正文≈摘要），并与 BM25 / dense / 同类项目默认融合参数对照。
注意：生产 embedding 为中文模型 BAAI/bge-small-zh-v1.5；NFCorpus 为英文医学语料，
其 dense 分数不能代表生产中文场景（仅用于观察“语义弱时权重需重新校准”和验证 BM25 基线）；
元数据通道的正式验证仍需匹配语言的公开集或真实中文语料；NFCorpus 只作背景证据，见 `docs/semantic-recall.md`。

数据：BEIR/NFCorpus（3,633 docs、323 test queries、12,334 qrels；标题+正文）；
从 hf-mirror 下载（corpus/queries parquet + qrels test.tsv）；数据只放 tmp/，不入库。
依赖（仅评测）：numpy、pyarrow。
用法：
  PYTHONPATH=tmp/public-bench/pylibs python3 scripts/public-title-recall-eval.py \
      --data-dir tmp/public-bench/nfcorpus --out-json tmp/public-bench/nfcorpus/results.json
"""
from __future__ import annotations

import argparse
import json
import math
import os
import re
import subprocess
import sys
import time
import urllib.request
from collections import Counter, defaultdict
from pathlib import Path

try:
    import numpy as np
    import pyarrow.parquet as pq
except ImportError as exc:  # pragma: no cover
    raise SystemExit("需要 numpy 与 pyarrow（仅评测工具）。可安装到工作区：\n  python3 -m pip install --target tmp/public-bench/pylibs numpy pyarrow") from exc

BASE = "https://hf-mirror.com/datasets"
FILES = {
    "corpus.parquet": f"{BASE}/BeIR/nfcorpus/resolve/main/corpus/corpus-00000-of-00001.parquet",
    "queries.parquet": f"{BASE}/BeIR/nfcorpus/resolve/main/queries/queries-00000-of-00001.parquet",
    "qrels_test.tsv": f"{BASE}/BeIR/nfcorpus-qrels/resolve/main/test.tsv",
}
STOP = set(
    "a an the and or of to in for on with by from at as is are was were be been being this that these those it its their our your we you i he she they them his her can could may might should would do does did not no but if then than so such about into over after before under between during without within which who whom whose what when where why how all any both each few more most other some only own same too very s t just don now".split()
)


def download(data_dir: Path) -> None:
    data_dir.mkdir(parents=True, exist_ok=True)
    for name, url in FILES.items():
        dst = data_dir / name
        if dst.is_file() and dst.stat().st_size > 0:
            continue
        print(f"下载 {name} ...", flush=True)
        req = urllib.request.Request(url, headers={"User-Agent": "feedstock-public-bench/1"})
        with urllib.request.urlopen(req, timeout=180) as r, open(dst, "wb") as f:
            while True:
                chunk = r.read(1 << 20)
                if not chunk:
                    break
                f.write(chunk)


def embed(url: str, texts: list[str], cache: Path) -> np.ndarray:
    if cache.exists():
        a = np.load(cache)
        print(f"  loaded {cache.name} shape={a.shape}", flush=True)
        return a
    out: list[list[float]] = []
    t0 = time.time()
    for i in range(0, len(texts), 64):
        chunk = texts[i : i + 64]
        body = json.dumps({"schema_version": "1", "texts": chunk}).encode()
        req = urllib.request.Request(url + "/v1/embed", data=body, headers={"content-type": "application/json"})
        with urllib.request.urlopen(req, timeout=120) as r:
            out += json.loads(r.read())["vectors"]
        if (i // 64 + 1) % 20 == 0:
            print(f"  embedded {min(i + 64, len(texts))}/{len(texts)} {time.time() - t0:.1f}s", flush=True)
    a = np.asarray(out, dtype=np.float32)
    np.save(cache, a)
    print(f"  cached {cache.name} shape={a.shape} in {time.time() - t0:.1f}s", flush=True)
    return a


def content_tokens(s: str) -> list[str]:
    return [w for w in re.findall(r"[a-z0-9]+", s.lower()) if w and w not in STOP]


def all_tokens(s: str) -> list[str]:
    return [w for w in re.findall(r"[a-z0-9]+", s.lower()) if w]


def build_bm25(texts: list[str], tokfn):
    postings: dict[str, list[tuple[int, int]]] = defaultdict(list)
    dl = []
    for i, t in enumerate(texts):
        toks = tokfn(t)
        dl.append(len(toks))
        for tok, tf in Counter(toks).items():
            postings[tok].append((i, tf))
    dl = np.array(dl, dtype=np.float32)
    avg = float(dl.mean())
    n = len(texts)
    idf = {tok: math.log(1 + (n - len(p) + 0.5) / (len(p) + 0.5)) for tok, p in postings.items()}
    return postings, idf, avg, dl


def bm25(q: str, postings, idf, avg: float, dl, tokfn, k1: float = 1.5, b: float = 0.75) -> dict[int, float]:
    sc: dict[int, float] = defaultdict(float)
    for tok in tokfn(q):
        idfv = idf.get(tok)
        if idfv is None:
            continue
        for d, tf in postings[tok]:
            sc[d] += idfv * (tf * (k1 + 1)) / (tf + k1 * (1 - b + b * dl[d] / avg))
    return sc


def rank_from(sc: dict[int, float], n: int, topn: int = 200) -> list[int]:
    items = sorted(sc.items(), key=lambda kv: (-kv[1], kv[0]))[:topn]
    ids = [d for d, _ in items]
    seen = set(ids)
    if len(ids) < topn:
        for d in range(n):
            if d not in seen:
                ids.append(d)
                seen.add(d)
                if len(ids) == topn:
                    break
    return ids


def metrics(ranks: list[list[int]], qrels: dict[int, dict[int, int]], k_list=(1, 5, 10, 100)) -> dict[str, float]:
    n = len(qrels)
    out: dict[str, float] = {f"recall@{k}": 0.0 for k in k_list}
    mrr = ndcg = 0.0
    for qi, rels in qrels.items():
        r = ranks[qi]
        for k in k_list:
            if any(d in rels for d in r[:k]):
                out[f"recall@{k}"] += 1
        pos = next((i for i, d in enumerate(r) if d in rels), None)
        if pos is not None and pos < 10:
            mrr += 1.0 / (pos + 1)
            dcg = sum(rels[d] / math.log2(i + 2) for i, d in enumerate(r[:10]) if d in rels)
            ideal = sum(rels[d] / math.log2(i + 2) for i, d in enumerate(sorted(rels, key=lambda d: -rels[d])[:10]))
            ndcg += dcg / ideal if ideal else 0.0
    for k in k_list:
        out[f"recall@{k}"] /= n
    out["mrr@10"] = mrr / n
    out["ndcg@10"] = ndcg / n
    return out


def rrf_query(chan: list[list[int]], weights: list[float], k: int = 5, topn: int = 200) -> list[int]:
    sc: dict[int, float] = defaultdict(float)
    for ranks, w in zip(chan, weights):
        for r, d in enumerate(ranks, start=1):
            sc[d] += w / (k + r)
    return [d for d, _ in sorted(sc.items(), key=lambda kv: (-kv[1], kv[0]))[:topn]]


def main(argv: list[str]) -> int:
    ap = argparse.ArgumentParser(description="BEIR/NFCorpus 标题+正文 多路召回验证")
    ap.add_argument("--data-dir", default="tmp/public-bench/nfcorpus")
    ap.add_argument("--embed-url", default=os.environ.get("EMBED_URL", ""))
    ap.add_argument("--embed-container", default="feedstock-demo-embedding-1")
    ap.add_argument("--out-json", default="tmp/public-bench/nfcorpus/results.json")
    args = ap.parse_args(argv)
    root = Path(args.data_dir)
    if not all((root / f).is_file() for f in FILES):
        download(root)
    url = args.embed_url
    if not url:
        ip = subprocess.check_output(["docker", "inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", args.embed_container], text=True).strip()
        url = f"http://{ip}:8080"
    ct = pq.read_table(root / "corpus.parquet")
    qt = pq.read_table(root / "queries.parquet")
    ids = ct.column("_id").to_pylist()
    titles = ct.column("title").to_pylist()
    # 正文截断到 2000 字符（≤ 服务端上限 4096；模拟“摘要”粒度并避免超长输入）。
    texts = [x[:2000] for x in ct.column("text").to_pylist()]
    qids_all = qt.column("_id").to_pylist()
    qtexts_all = qt.column("text").to_pylist()
    qmap_all = {q: t for q, t in zip(qids_all, qtexts_all)}
    rel_raw: dict[str, dict[str, int]] = defaultdict(dict)
    for line in (root / "qrels_test.tsv").read_text(encoding="utf-8").splitlines():
        if line.startswith("query-id") or not line.strip():
            continue
        parts = line.split("\t")
        if len(parts) < 3:
            continue
        q, c, s = parts[0], parts[1], int(float(parts[2]))
        if s > 0:
            rel_raw[q][c] = s
    qids = sorted([q for q in qids_all if q in rel_raw], key=lambda q: qids_all.index(q))
    queries = [qmap_all[q] for q in qids]
    cid2i = {c: i for i, c in enumerate(ids)}
    qrels = {qi: {cid2i[c]: s for c, s in rel_raw[q].items() if c in cid2i} for qi, q in enumerate(qids)}
    print(f"docs={len(ids)} queries_all={len(qids_all)} test_queries={len(qids)} qrels={sum(len(v) for v in qrels.values())}", flush=True)

    t_emb = embed(url, titles, root / "title_emb.npy")
    b_emb = embed(url, texts, root / "text_emb.npy")
    q_emb = embed(url, queries, root / "query_emb.npy")

    def norm(a):
        n = np.linalg.norm(a, axis=1, keepdims=True)
        n[n == 0] = 1.0
        return a / n

    t_emb, b_emb, q_emb = norm(t_emb), norm(b_emb), norm(q_emb)

    print("building BM25...", flush=True)
    post_b, idf_b, avg_b, dl_b = build_bm25(texts, all_tokens)
    post_tb, idf_tb, avg_tb, dl_tb = build_bm25([t + " " + x for t, x in zip(titles, texts)], all_tokens)
    post_t, idf_t, avg_t, dl_t = build_bm25(titles, all_tokens)
    bm_b = [rank_from(bm25(q, post_b, idf_b, avg_b, dl_b, all_tokens), len(ids)) for q in queries]
    bm_tb = [rank_from(bm25(q, post_tb, idf_tb, avg_tb, dl_tb, all_tokens), len(ids)) for q in queries]
    bm_t = [rank_from(bm25(q, post_t, idf_t, avg_t, dl_t, all_tokens), len(ids)) for q in queries]

    print("computing dense rankings...", flush=True)
    d_body: list[list[int]] = []
    d_title: list[list[int]] = []
    for i in range(len(queries)):
        sb = b_emb @ q_emb[i]
        st = t_emb @ q_emb[i]
        ib = np.argpartition(-sb, 199)[:200]
        ib = ib[np.argsort(-sb[ib])]
        d_body.append(ib.tolist())
        it = np.argpartition(-st, 199)[:200]
        it = it[np.argsort(-st[it])]
        d_title.append(it.tolist())

    # 元数据词法（标题内容词覆盖）近似“名称/标题匹配”；自然语言查询下比精确子串更适用。
    tlex: list[list[int]] = []
    for q in queries:
        qset = set(content_tokens(q))
        scored = []
        for i, title in enumerate(titles):
            tset = set(content_tokens(title))
            if not qset or not tset:
                continue
            hit = sum(1 for w in qset if w in tset)
            if hit > 0:
                scored.append((hit / len(qset), hit, i))
        scored.sort(key=lambda x: (-x[0], -x[1], x[2]))
        order = [i for _, _, i in scored][:200]
        seen = set(order)
        if len(order) < 200:
            for i in range(len(ids)):
                if i not in seen:
                    order.append(i)
                    seen.add(i)
                    if len(order) == 200:
                        break
        tlex.append(order)

    results: dict[str, dict[str, float]] = {}

    def add(name: str, ranks: list[list[int]]) -> None:
        results[name] = metrics(ranks, qrels)
        m = results[name]
        print(
            f"{name:52s} R@1={m['recall@1']:.3f} R@5={m['recall@5']:.3f} R@10={m['recall@10']:.3f} "
            f"R@100={m['recall@100']:.3f} MRR={m['mrr@10']:.3f} nDCG@10={m['ndcg@10']:.4f}",
            flush=True,
        )

    add("dense_body(bge-small-zh)", d_body)
    add("dense_title(bge-small-zh)", d_title)
    add("bm25_body", bm_b)
    add("bm25_title+body", bm_tb)
    add("bm25_title", bm_t)
    add("title_lexical_coverage", tlex)
    variants = [
        ("rrf_equal(title_body_bm25,dense_body,k=60)", [bm_tb, d_body], [1.0, 1.0], 60),
        ("rrf_ragflow_ratio_0.7_bm25_0.3_dense(k=60)", [bm_tb, d_body], [0.7, 0.3], 60),
        ("rrf_fastgpt_equal(k=5)", [bm_tb, d_body], [1.0, 1.0], 5),
        ("rrf_metadata_first(title_lex2.5,title_vec1.5,bm25_body0.5,dense_body1.0,k=5)", [tlex, d_title, bm_b, d_body], [2.5, 1.5, 0.5, 1.0], 5),
        ("rrf_metadata_first(k=60)", [tlex, d_title, bm_b, d_body], [2.5, 1.5, 0.5, 1.0], 60),
        ("rrf_vec_only(title1.5,body1.0,k=5)", [d_title, d_body], [1.5, 1.0], 5),
        ("rrf_vec_only(title1.5,body1.0,k=60)", [d_title, d_body], [1.5, 1.0], 60),
    ]
    for label, chans, ws, k in variants:
        add(label, [rrf_query([ch[qi] for ch in chans], ws, k=k) for qi in range(len(queries))])

    out = {
        "dataset": "BEIR/NFCorpus",
        "source": "https://hf-mirror.com/datasets/BeIR/nfcorpus (mirror of BEIR/NFCorpus)",
        "docs": len(ids),
        "test_queries": len(qids),
        "qrels": sum(len(v) for v in qrels.values()),
        "embedding_model": "BAAI/bge-small-zh-v1.5 (production model; English corpus -> dense is NOT representative)",
        "published_reference": {"BEIR BM25 nDCG@10 (NFCorpus)": 0.325, "source": "BEIR benchmark / Thakur et al. 2021"},
        "metrics": results,
    }
    outp = Path(args.out_json)
    outp.parent.mkdir(parents=True, exist_ok=True)
    outp.write_text(json.dumps(out, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    print("wrote", outp)
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
