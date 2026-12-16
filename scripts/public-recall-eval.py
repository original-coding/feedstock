#!/usr/bin/env python3
"""公开检索数据集召回评测：C-MTEB/EcomRetrieval（中文商品标题检索）。

目的：用公开数据验证语义/词法/加权 RRF 的召回表现，并与公开基线、同类项目默认融合参数对比。
- 数据集：C-MTEB/EcomRetrieval（100,902 条商品标题、1,000 条查询、每条查询 1 个相关文档）；
  通过 hf-mirror 下载（HF 主站不可达时可用镜像）；qrels 来自 C-MTEB/EcomRetrieval-qrels。
- Embedding：调用运行中的 feedstock embedding 服务（默认 BAAI/bge-small-zh-v1.5）。
- 检索变体：dense（无/有 BGE 查询指令）、BM25（字符 bigram）、加权 RRF、RAGFlow/FastGPT 默认权重对照、
  权重/k 网格扫描、语义下限（floor）影响。
- 指标：Recall@1/5/10/100、MRR@10、nDCG@10（C-MTEB 检索主指标为 nDCG@10，BEIR 口径）。
- 依赖（仅评测工具，不是运行时依赖）：numpy、pyarrow。示例安装：
    python3 -m pip install --target tmp/public-bench/pylibs numpy pyarrow
  （本机 pyarrow 已可用；numpy 可装到工作区 tmp/public-bench/pylibs，不污染系统。）
- 用法：
    PYTHONPATH=tmp/public-bench/pylibs python3 scripts/public-recall-eval.py \
        --data-dir tmp/public-bench/ecom --out-json tmp/public-bench/ecom/results.json
  embedding 地址默认从 docker 容器 feedstock-demo-embedding-1 解析，也可用 --embed-url 或 EMBED_URL 指定。

说明：EcomRetrieval 只有“商品标题”一个文本字段，没有项目名/标签/文件路径等独立描述符元数据；
本脚本验证 dense/BM25/RRF/权重/k/floor 与同类项目默认融合参数，不覆盖元数据通道（由演示集与真实语料评测覆盖）。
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
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

try:
    import numpy as np
    import pyarrow.parquet as pq
except ImportError as exc:  # pragma: no cover - 工具依赖提示
    raise SystemExit(
        "需要 numpy 与 pyarrow（仅评测工具）。可执行：\n"
        "  python3 -m pip install --target tmp/public-bench/pylibs numpy pyarrow\n"
        "然后以 PYTHONPATH=tmp/public-bench/pylibs 运行。"
    ) from exc

INSTRUCTION = "为这个句子生成表示以用于检索相关文章："
BASE = "https://hf-mirror.com/datasets/C-MTEB"
FILES = {
    "corpus.parquet": f"{BASE}/EcomRetrieval/resolve/main/data/corpus-00000-of-00001-7f0e87850b5c9454.parquet",
    "queries.parquet": f"{BASE}/EcomRetrieval/resolve/main/data/queries-00000-of-00001-46d6d2b2f0ad8826.parquet",
    "qrels.parquet": f"{BASE}/EcomRetrieval-qrels/resolve/main/data/dev-00000-of-00001-42566aaf5580f662.parquet",
}


def download_data(data_dir: Path) -> None:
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


def embed_batch(url: str, texts: list[str]) -> list[list[float]]:
    body = json.dumps({"schema_version": "1", "texts": texts}).encode()
    req = urllib.request.Request(url + "/v1/embed", data=body, headers={"content-type": "application/json"})
    with urllib.request.urlopen(req, timeout=180) as r:
        return json.loads(r.read())["vectors"]


def embed_all(url: str, texts: list[str], cache: Path, workers: int = 4, batch: int = 64) -> np.ndarray:
    if cache.exists():
        arr = np.load(cache)
        print(f"  loaded {cache.name} shape={arr.shape}", flush=True)
        return arr
    batches = [texts[i : i + batch] for i in range(0, len(texts), batch)]
    out: list[list[float]] = []
    t0 = time.time()
    with ThreadPoolExecutor(max_workers=workers) as ex:
        for i, vecs in enumerate(ex.map(lambda b: embed_batch(url, b), batches)):
            out.extend(vecs)
            if (i + 1) % 200 == 0:
                print(f"  embedded {min((i + 1) * batch, len(texts))}/{len(texts)} in {time.time() - t0:.1f}s", flush=True)
    arr = np.asarray(out, dtype=np.float32)
    np.save(cache, arr)
    print(f"  cached {cache.name} shape={arr.shape} in {time.time() - t0:.1f}s", flush=True)
    return arr


def tokenize(text: str) -> list[str]:
    seq = re.sub(r"[^0-9a-z\u4e00-\u9fff]+", "", text.lower())
    if len(seq) <= 1:
        return [seq] if seq else []
    return [seq[i : i + 2] for i in range(len(seq) - 1)]


def build_bm25(texts: list[str], k1: float = 1.5, b: float = 0.75):
    n = len(texts)
    postings: dict[str, list[tuple[int, int]]] = defaultdict(list)
    doclen = np.zeros(n, dtype=np.float32)
    for i, t in enumerate(texts):
        toks = tokenize(t)
        doclen[i] = len(toks)
        for tok, tf in Counter(toks).items():
            postings[tok].append((i, tf))
    avgdl = float(doclen.mean()) if n else 0.0
    df = {tok: len(p) for tok, p in postings.items()}
    idf = {tok: math.log(1 + (n - dfv + 0.5) / (dfv + 0.5)) for tok, dfv in df.items()}
    return postings, idf, avgdl, doclen, k1, b


def bm25_scores(query: str, postings, idf, avgdl, doclen, k1: float, b: float) -> dict[int, float]:
    scores: dict[int, float] = defaultdict(float)
    for tok in tokenize(query):
        idfv = idf.get(tok)
        if idfv is None:
            continue
        for doc, tf in postings[tok]:
            dl = doclen[doc]
            scores[doc] += idfv * (tf * (k1 + 1)) / (tf + k1 * (1 - b + b * dl / avgdl))
    return scores


def rank_from_scores(scores: dict[int, float], n_total: int, topn: int) -> list[int]:
    items = sorted(scores.items(), key=lambda kv: (-kv[1], kv[0]))[:topn]
    ids = [d for d, _ in items]
    if len(ids) < topn:
        seen = set(ids)
        for d in range(n_total):
            if d not in seen:
                ids.append(d)
                if len(ids) == topn:
                    break
    return ids


def metrics(ranks: list[list[int]], qrels: dict[int, int], k_list=(1, 5, 10, 100)) -> dict[str, float]:
    n = len(qrels)
    out: dict[str, float] = {f"recall@{k}": 0.0 for k in k_list}
    mrr = ndcg = 0.0
    for qi, rel in qrels.items():
        r = ranks[qi]
        for k in k_list:
            if rel in r[:k]:
                out[f"recall@{k}"] += 1
        pos = next((i for i, d in enumerate(r) if d == rel), None)
        if pos is not None and pos < 10:
            mrr += 1.0 / (pos + 1)
            ndcg += 1.0 / math.log2(pos + 2)
    for k in k_list:
        out[f"recall@{k}"] /= n
    out["mrr@10"] = mrr / n
    out["ndcg@10"] = ndcg / n
    return out


def rrf_query(chan_ranks: list[list[int]], weights: list[float], k: int = 60, topn: int = 100) -> list[int]:
    scores: dict[int, float] = defaultdict(float)
    for ranks, w in zip(chan_ranks, weights):
        for r, d in enumerate(ranks, start=1):
            scores[d] += w / (k + r)
    return [d for d, _ in sorted(scores.items(), key=lambda kv: (-kv[1], kv[0]))[:topn]]


def linear_query(lex_scores: dict[int, float], cos_scores, w_lex: float, w_sem: float, topn: int = 100) -> list[int]:
    if lex_scores:
        mx = max(lex_scores.values())
        mn = min(lex_scores.values())
        lexn = {d: (s - mn) / (mx - mn) if mx > mn else 1.0 for d, s in lex_scores.items()}
    else:
        lexn = {}
    items = [(w_lex * lexn.get(d, 0.0) + w_sem * max(0.0, float(cos_scores[d])), d) for d in range(len(cos_scores))]
    items.sort(key=lambda kv: (-kv[0], kv[1]))
    return [d for _, d in items[:topn]]


def main(argv: list[str]) -> int:
    ap = argparse.ArgumentParser(description="C-MTEB/EcomRetrieval 公开召回评测")
    ap.add_argument("--data-dir", default="tmp/public-bench/ecom")
    ap.add_argument("--embed-url", default=os.environ.get("EMBED_URL", ""))
    ap.add_argument("--embed-container", default="feedstock-demo-embedding-1")
    ap.add_argument("--out-json", default="tmp/public-bench/ecom/results.json")
    ap.add_argument("--no-download", action="store_true")
    ap.add_argument("--grid", action="store_true", help="额外输出 BM25 权重 × RRF k 网格")
    args = ap.parse_args(argv)
    root = Path(args.data_dir)
    if not all((root / f).is_file() for f in FILES):
        if args.no_download:
            raise SystemExit(f"缺少数据文件，请先下载到 {root} 或去掉 --no-download")
        download_data(root)
    url = args.embed_url
    if not url:
        ip = subprocess.check_output(
            ["docker", "inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", args.embed_container], text=True
        ).strip()
        url = f"http://{ip}:8080"
    print("embed url:", url, flush=True)

    corpus_t = pq.read_table(root / "corpus.parquet")
    query_t = pq.read_table(root / "queries.parquet")
    qrels_t = pq.read_table(root / "qrels.parquet")
    corpus = corpus_t.column("text").to_pylist()
    cids = corpus_t.column("id").to_pylist()
    queries = query_t.column("text").to_pylist()
    qids = query_t.column("id").to_pylist()
    qid2idx = {q: i for i, q in enumerate(qids)}
    cid2idx = {c: i for i, c in enumerate(cids)}
    qrels: dict[int, int] = {}
    for row in qrels_t.to_pylist():
        qi = qid2idx.get(row["qid"])
        di = cid2idx.get(row["pid"])
        if qi is not None and di is not None and row["score"] > 0:
            qrels[qi] = di
    print(f"corpus={len(corpus)} queries={len(queries)} qrels={len(qrels)}", flush=True)

    c_emb = embed_all(url, corpus, root / f"corpus_emb_{len(corpus)}.npy")
    q_plain = embed_all(url, queries, root / f"query_plain_emb_{len(queries)}.npy")
    q_inst = embed_all(url, [INSTRUCTION + q for q in queries], root / f"query_inst_emb_{len(queries)}.npy")

    def norm(a):
        n = np.linalg.norm(a, axis=1, keepdims=True)
        n[n == 0] = 1.0
        return a / n

    c_emb, q_plain, q_inst = norm(c_emb), norm(q_plain), norm(q_inst)

    print("building BM25...", flush=True)
    t0 = time.time()
    postings, idf, avgdl, doclen, k1, b = build_bm25(corpus)
    print(f"  bm25 built in {time.time() - t0:.1f}s (vocab={len(postings)})", flush=True)
    bm_scores = [bm25_scores(q, postings, idf, avgdl, doclen, k1, b) for q in queries]
    bm_ranks = [rank_from_scores(sc, len(corpus), 100) for sc in bm_scores]

    print("computing dense scores/rankings...", flush=True)
    dense_plain_scores = []
    dense_inst_scores = []
    d_plain: list[list[int]] = []
    d_inst: list[list[int]] = []
    for i in range(len(queries)):
        sp = c_emb @ q_plain[i]
        si = c_emb @ q_inst[i]
        dense_plain_scores.append(sp)
        dense_inst_scores.append(si)
        for sc, dst in ((sp, d_plain), (si, d_inst)):
            idx = np.argpartition(-sc, 99)[:100]
            idx = idx[np.argsort(-sc[idx])]
            dst.append(idx.tolist())

    rel_plain = np.array([float(dense_plain_scores[qi][di]) for qi, di in qrels.items()])
    rel_inst = np.array([float(dense_inst_scores[qi][di]) for qi, di in qrels.items()])
    diag = {}
    for name, a in (("relevant_cos_plain", rel_plain), ("relevant_cos_instr", rel_inst)):
        diag[name] = {
            "min": float(a.min()),
            "p10": float(np.percentile(a, 10)),
            "median": float(np.median(a)),
            "p75": float(np.percentile(a, 75)),
            "lt_0.50_pct": float(np.mean(a < 0.5) * 100),
        }
        print(f"{name}: {diag[name]}", flush=True)

    results: dict[str, dict[str, float]] = {}

    def add(name: str, ranks: list[list[int]]) -> None:
        results[name] = metrics(ranks, qrels)
        m = results[name]
        print(
            f"{name:38s} R@1={m['recall@1']:.4f} R@5={m['recall@5']:.4f} R@10={m['recall@10']:.4f} "
            f"R@100={m['recall@100']:.4f} MRR@10={m['mrr@10']:.4f} nDCG@10={m['ndcg@10']:.4f}",
            flush=True,
        )

    add("dense_plain(no-instr)", d_plain)
    add("dense_instr(BGE-instruction)", d_inst)
    add("bm25_bigram", bm_ranks)

    # dense floor effects (only semantic channel; lexical hits would be unconditional in the full design)
    for floor in (0.30, 0.40, 0.45, 0.50, 0.55):
        ranks = []
        for sp in dense_plain_scores:
            idx = [i for i in np.argsort(-sp)[:200] if sp[i] >= floor][:100]
            ranks.append(idx)
        add(f"dense_plain_floor_{floor:.2f}", ranks)

    def fuse(wl: float, wd: float, k: int = 60, dense: str = "plain", floor_sem: float = 0.0) -> list[list[int]]:
        out = []
        for qi in range(len(queries)):
            sp = dense_plain_scores[qi] if dense == "plain" else dense_inst_scores[qi]
            if floor_sem > 0:
                idx = [i for i in np.argsort(-sp)[:100] if sp[i] >= floor_sem][:100]
            else:
                idx = d_plain[qi] if dense == "plain" else d_inst[qi]
            out.append(rrf_query([bm_ranks[qi], idx], [wl, wd], k=k))
        return out

    # Reference-like defaults + calibrated design point
    add("rrf_fastgpt_default_equal(k=60)", fuse(0.5, 0.5, 60, "plain"))
    add("rrf_equal(k=2,plain)", fuse(1.0, 1.0, 2, "plain"))
    add("rrf_ragflow_ratio_0.7_0.3(k=60)", fuse(0.7, 0.3, 60, "plain"))
    add("rrf_lex_gt_sem_2.0_1.0(k=60)", fuse(2.0, 1.0, 60, "plain"))
    add("rrf_calibrated_bm25_0.5_dense_1.0(k=5)", fuse(0.5, 1.0, 5, "plain"))
    add("rrf_calibrated_bm25_0.5_dense_1.0(k=5,floor0.50)", fuse(0.5, 1.0, 5, "plain", 0.50))
    add("rrf_calibrated_bm25_0.6_dense_1.0(k=2)", fuse(0.6, 1.0, 2, "plain"))

    lin = [linear_query(bm_scores[qi], dense_plain_scores[qi], 0.7, 0.3) for qi in range(len(queries))]
    add("linear_ragflow_approx(0.7/0.3)", lin)

    grid = None
    if args.grid:
        grid = []
        for wl in (0.3, 0.4, 0.5, 0.6, 0.8, 1.0):
            for k in (2, 5, 10, 20, 60):
                m = metrics(fuse(wl, 1.0, k, "plain"), qrels)
                grid.append({"bm25_weight": wl, "dense_weight": 1.0, "rrf_k": k, **m})
        print("\n== BM25 weight × RRF k grid (dense=1.0) ==")
        for row in grid:
            print(
                f"w={row['bm25_weight']:.1f} k={row['rrf_k']:>2} R@1={row['recall@1']:.3f} R@5={row['recall@5']:.3f} "
                f"R@10={row['recall@10']:.3f} R@100={row['recall@100']:.3f} nDCG@10={row['ndcg@10']:.4f}"
            )

    out = {
        "dataset": "C-MTEB/EcomRetrieval",
        "source": "https://hf-mirror.com/datasets/C-MTEB/EcomRetrieval (mirror of C-MTEB)",
        "corpus": len(corpus),
        "queries": len(queries),
        "qrels": len(qrels),
        "embedding_model": "BAAI/bge-small-zh-v1.5 (feedstock embedding service)",
        "published_reference": {"model": "BAAI/bge-small-zh-v1.5", "EcomRetrieval_nDCG@10": 55.71, "source": "C-MTEB leaderboard / C-Pack paper (retrieval main metric NDCG@10)"},
        "diagnostics": diag,
        "metrics": results,
        "grid": grid,
    }
    outp = Path(args.out_json)
    outp.parent.mkdir(parents=True, exist_ok=True)
    outp.write_text(json.dumps(out, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    print("wrote", outp)
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
