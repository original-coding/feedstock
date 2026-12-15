#!/usr/bin/env python3
"""Repeatable model comparison for the feedstock embedding service.

Compares the candidate models on a small synthetic Chinese regression set:
semantic recall, synonym/abbreviation queries and English identifier/mixed
queries, plus load time, inference latency, memory, model size and license.

Usage (from src/embedding, after ``uv sync``)::

    uv run python eval/run_eval.py --offline
    uv run python eval/run_eval.py --offline --json-out ../../tmp/embedding-eval.json

Each model is evaluated in its own subprocess so RSS and load time are not
polluted by the other model. Remove ``--offline`` to let fastembed download
models through ``HF_ENDPOINT`` first. The dataset is synthetic and does not
replace acceptance on real business corpora.
"""

from __future__ import annotations

import argparse
import json
import math
import os
import platform
import statistics
import subprocess
import sys
import tempfile
import time
from datetime import datetime, timezone
from pathlib import Path
from typing import Any

EVAL_DIR = Path(__file__).resolve().parent
SRC_DIR = EVAL_DIR.parent
if str(SRC_DIR) not in sys.path:
    sys.path.insert(0, str(SRC_DIR))

from feedstock_embedding.backends import FastEmbedBackend  # noqa: E402
from feedstock_embedding.config import Settings  # noqa: E402
from feedstock_embedding.service import normalize_vector  # noqa: E402

CANDIDATE_MODELS = [
    "BAAI/bge-small-zh-v1.5",
    "sentence-transformers/paraphrase-multilingual-MiniLM-L12-v2",
]
DEFAULT_DATASET = EVAL_DIR / "dataset.json"
CATEGORY_LABELS = {
    "semantic": "语义召回",
    "synonym": "同义/简称",
    "identifier": "英文标识符/中英混合",
}
CATEGORY_ORDER = ["semantic", "synonym", "identifier"]
TOP_K = 3


# ---------------------------------------------------------------------------
# Dataset and metrics (pure functions; unit-tested in tests/embedding)
# ---------------------------------------------------------------------------


def load_dataset(path: Path) -> dict[str, Any]:
    dataset = json.loads(Path(path).read_text(encoding="utf-8"))
    documents = dataset.get("documents")
    queries = dataset.get("queries")
    if not isinstance(documents, list) or not documents:
        raise ValueError("dataset.documents must be a non-empty list")
    if not isinstance(queries, list) or not queries:
        raise ValueError("dataset.queries must be a non-empty list")

    doc_ids: set[str] = set()
    for document in documents:
        for field in ("id", "title", "text"):
            if not isinstance(document.get(field), str) or not document[field]:
                raise ValueError(f"document is missing {field!r}: {document!r}")
        if document["id"] in doc_ids:
            raise ValueError(f"duplicate document id: {document['id']}")
        doc_ids.add(document["id"])

    query_ids: set[str] = set()
    for query in queries:
        for field in ("id", "query", "category"):
            if not isinstance(query.get(field), str) or not query[field]:
                raise ValueError(f"query is missing {field!r}: {query!r}")
        if query["id"] in query_ids:
            raise ValueError(f"duplicate query id: {query['id']}")
        query_ids.add(query["id"])
        relevant = query.get("relevant")
        if not isinstance(relevant, list) or not relevant:
            raise ValueError(f"query {query['id']} needs a non-empty relevant list")
        unknown = [doc_id for doc_id in relevant if doc_id not in doc_ids]
        if unknown:
            raise ValueError(f"query {query['id']} references unknown documents: {unknown}")
    return dataset


def cosine(left: list[float], right: list[float]) -> float:
    if len(left) != len(right):
        raise ValueError("vectors must have the same length")
    return math.fsum(a * b for a, b in zip(left, right))


def rank_documents(
    query_vector: list[float],
    doc_vectors: list[list[float]],
    doc_ids: list[str],
    relevant: list[str],
    *,
    top_k: int = TOP_K,
) -> dict[str, Any]:
    """Rank all documents for one query and return the per-query metrics."""
    if len(doc_vectors) != len(doc_ids):
        raise ValueError("doc_vectors and doc_ids must have the same length")
    if not relevant:
        raise ValueError("relevant must not be empty")
    missing = [doc_id for doc_id in relevant if doc_id not in doc_ids]
    if missing:
        raise ValueError(f"relevant documents not in corpus: {missing}")

    scored = sorted(
        ((cosine(query_vector, vector), doc_id) for doc_id, vector in zip(doc_ids, doc_vectors)),
        key=lambda item: (-item[0], item[1]),
    )
    ranks = {doc_id: index + 1 for index, (_score, doc_id) in enumerate(scored)}
    first_rank = min(ranks[doc_id] for doc_id in relevant)
    top = scored[:top_k]
    top_ids = [doc_id for _score, doc_id in top]
    hits_in_top_k = sum(1 for doc_id in relevant if ranks[doc_id] <= top_k)
    return {
        "top": [{"id": doc_id, "score": round(score, 6)} for score, doc_id in top],
        "top1": {"id": top[0][1], "score": round(top[0][0], 6)},
        "first_relevant_rank": first_rank,
        "hit@1": first_rank == 1,
        "hit@3": first_rank <= top_k,
        "recall@3": hits_in_top_k / len(relevant),
        "reciprocal_rank": 1.0 / first_rank,
    }


def summarize(rows: list[dict[str, Any]]) -> dict[str, Any]:
    count = len(rows)
    if count == 0:
        return {"queries": 0, "hit@1": 0.0, "hit@3": 0.0, "recall@3": 0.0, "mrr": 0.0}
    return {
        "queries": count,
        "hit@1": round(sum(1 for row in rows if row["hit@1"]) / count, 4),
        "hit@3": round(sum(1 for row in rows if row["hit@3"]) / count, 4),
        "recall@3": round(sum(row["recall@3"] for row in rows) / count, 4),
        "mrr": round(sum(row["reciprocal_rank"] for row in rows) / count, 4),
    }


def _percentile(values: list[float], percentile: float) -> float:
    if not values:
        return 0.0
    ordered = sorted(values)
    index = min(len(ordered) - 1, max(0, math.ceil(percentile / 100.0 * len(ordered)) - 1))
    return ordered[index]


def latency_stats(values: list[float]) -> dict[str, float]:
    return {
        "mean_ms": round(statistics.fmean(values), 2),
        "p50_ms": round(_percentile(values, 50), 2),
        "p95_ms": round(_percentile(values, 95), 2),
        "min_ms": round(min(values), 2),
        "max_ms": round(max(values), 2),
    }


# ---------------------------------------------------------------------------
# Runtime introspection
# ---------------------------------------------------------------------------


def _rss_snapshot() -> dict[str, float] | None:
    status_path = Path("/proc/self/status")
    try:
        lines = status_path.read_text(encoding="utf-8").splitlines()
    except OSError:
        return None
    values: dict[str, float] = {}
    for line in lines:
        if line.startswith("VmRSS:"):
            values["rss_mb"] = int(line.split()[1]) / 1024.0
        elif line.startswith("VmHWM:"):
            values["peak_rss_mb"] = int(line.split()[1]) / 1024.0
    if "rss_mb" not in values:
        return None
    return {
        "rss_mb": round(values.get("rss_mb", 0.0), 1),
        "peak_rss_mb": round(values.get("peak_rss_mb", values.get("rss_mb", 0.0)), 1),
    }


def _environment() -> dict[str, Any]:
    cpu = None
    try:
        for line in Path("/proc/cpuinfo").read_text(encoding="utf-8").splitlines():
            if line.lower().startswith("model name"):
                cpu = line.split(":", 1)[1].strip()
                break
    except OSError:
        pass
    import fastembed

    return {
        "timestamp_utc": datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        "python": platform.python_version(),
        "platform": platform.platform(),
        "fastembed": fastembed.__version__,
        "cpu": cpu,
        "cpu_count": os.cpu_count(),
    }


def _model_entry(model_name: str) -> dict[str, Any]:
    from fastembed import TextEmbedding

    for entry in TextEmbedding.list_supported_models():
        if entry["model"].lower() == model_name.lower():
            return entry
    raise ValueError(f"fastembed does not support model: {model_name}")


def _cache_info(cache_dir: Path, hf_repo: str) -> dict[str, Any]:
    folder = "models--" + hf_repo.replace("/", "--")
    snapshots_dir = cache_dir / folder / "snapshots"
    revisions = sorted(p.name for p in snapshots_dir.iterdir() if p.is_dir()) if snapshots_dir.is_dir() else []
    real_files: dict[str, int] = {}
    for revision in revisions:
        for dirpath, _dirnames, filenames in os.walk(snapshots_dir / revision):
            for filename in filenames:
                path = Path(dirpath) / filename
                try:
                    real = path.resolve(strict=True)
                    real_files[str(real)] = real.stat().st_size
                except OSError:
                    continue
    size_bytes = sum(real_files.values())
    return {
        "revisions": revisions,
        "size_bytes": size_bytes,
        "size_mb": round(size_bytes / (1024 * 1024), 1),
    }


# ---------------------------------------------------------------------------
# Evaluation
# ---------------------------------------------------------------------------


def evaluate_model(
    model_name: str,
    dataset: dict[str, Any],
    *,
    runs: int = 10,
    single_runs: int = 30,
    offline: bool = False,
) -> dict[str, Any]:
    if offline:
        os.environ["HF_HUB_OFFLINE"] = "1"
    entry = _model_entry(model_name)
    cache_dir = Settings.from_env().cache_dir
    backend = FastEmbedBackend(
        model_name=model_name,
        cache_dir=cache_dir,
        model_id=model_name,
        model_version=f"{model_name.rsplit('/', 1)[-1]}-1",
    )

    started = time.perf_counter()
    backend.load()
    load_seconds = round(time.perf_counter() - started, 3)
    memory_after_load = _rss_snapshot()

    documents = dataset["documents"]
    queries = dataset["queries"]
    doc_ids = [document["id"] for document in documents]
    doc_texts = [document["text"] for document in documents]
    query_texts = [query["query"] for query in queries]

    def embed_unit(texts: list[str]) -> list[list[float]]:
        return [normalize_vector(vector, backend.dimension) for vector in backend.embed(texts)]

    # Warm up tokenizer/ORT so latency numbers reflect steady-state inference.
    for _ in range(2):
        embed_unit(doc_texts)
        embed_unit(query_texts[:2])
    doc_vectors = embed_unit(doc_texts)
    query_vectors = embed_unit(query_texts)

    rows: list[dict[str, Any]] = []
    for query, query_vector in zip(queries, query_vectors):
        ranking = rank_documents(query_vector, doc_vectors, doc_ids, query["relevant"])
        rows.append(
            {
                "id": query["id"],
                "query": query["query"],
                "category": query["category"],
                "relevant": query["relevant"],
                **ranking,
            }
        )

    categories = [category for category in CATEGORY_ORDER if any(row["category"] == category for row in rows)]
    for category in sorted({row["category"] for row in rows}):
        if category not in categories:
            categories.append(category)

    batch_times: list[float] = []
    for _ in range(runs):
        started = time.perf_counter()
        embed_unit(doc_texts)
        batch_times.append((time.perf_counter() - started) * 1000.0)

    single_times: list[float] = []
    for index in range(single_runs):
        query_text = query_texts[index % len(query_texts)]
        started = time.perf_counter()
        embed_unit([query_text])
        single_times.append((time.perf_counter() - started) * 1000.0)

    memory_after = _rss_snapshot()
    cache = _cache_info(Path(cache_dir), entry["sources"]["hf"])

    model_short = model_name.rsplit("/", 1)[-1]
    return {
        "model": model_name,
        "model_short": model_short,
        "model_id": model_name,
        "model_version": f"{model_short}-1",
        "dimension": backend.dimension,
        "license": entry.get("license"),
        "hf_repo": entry["sources"]["hf"],
        "model_file": entry.get("model_file"),
        "cache_revisions": cache["revisions"],
        "model_size_mb": cache["size_mb"],
        "load_seconds": load_seconds,
        "latency": {
            "batch_docs": {
                "documents": len(doc_texts),
                "runs": runs,
                **latency_stats(batch_times),
            },
            "single_query": {
                "queries": len(query_texts),
                "runs": single_runs,
                **latency_stats(single_times),
            },
        },
        "memory": {
            "rss_after_load_mb": (memory_after_load or {}).get("rss_mb"),
            "rss_after_eval_mb": (memory_after or {}).get("rss_mb"),
            "peak_rss_mb": (memory_after or {}).get("peak_rss_mb"),
        },
        "metrics": {
            "overall": summarize(rows),
            "by_category": {category: summarize([row for row in rows if row["category"] == category]) for category in categories},
        },
        "queries": rows,
        "environment": _environment(),
    }


# ---------------------------------------------------------------------------
# Rendering
# ---------------------------------------------------------------------------


def _fmt_pct(value: float) -> str:
    return f"{value * 100:.1f}%"


def render_markdown(results: list[dict[str, Any]], dataset: dict[str, Any]) -> str:
    models = [result["model_short"] for result in results]
    lines: list[str] = []
    lines.append("### 总体指标")
    lines.append("")
    header = "| 模型 | 维度 | 许可证 | Hit@1 | Hit@3 | Recall@3 | MRR | 加载 (s) | 单条查询 P50 / P95 (ms) | 批量 16 文档 P50 (ms) | 模型体积 (MB) | 加载后 / 峰值 RSS (MB) |"
    lines.append(header)
    lines.append("| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |")
    for result in results:
        overall = result["metrics"]["overall"]
        single = result["latency"]["single_query"]
        batch = result["latency"]["batch_docs"]
        memory = result["memory"]
        rss = (
            f"{memory['rss_after_load_mb']} / {memory['peak_rss_mb']}"
            if memory["rss_after_load_mb"] is not None
            else "n/a"
        )
        lines.append(
            "| "
            + " | ".join(
                [
                    f"`{result['model']}`",
                    str(result["dimension"]),
                    str(result["license"]),
                    _fmt_pct(overall["hit@1"]),
                    _fmt_pct(overall["hit@3"]),
                    _fmt_pct(overall["recall@3"]),
                    f"{overall['mrr']:.3f}",
                    f"{result['load_seconds']:.2f}",
                    f"{single['p50_ms']:.1f} / {single['p95_ms']:.1f}",
                    f"{batch['p50_ms']:.1f}",
                    f"{result['model_size_mb']:.1f}",
                    rss,
                ]
            )
            + " |"
        )
    lines.append("")
    lines.append("### 分类别指标（Hit@1 / MRR）")
    lines.append("")
    lines.append("| 类别 | 查询数 | " + " | ".join(f"{name} Hit@1 | {name} MRR" for name in models) + " |")
    lines.append("| --- | --- | " + " | ".join("--- | ---" for _ in models) + " |")
    for category in CATEGORY_ORDER:
        if not any(category in result["metrics"]["by_category"] for result in results):
            continue
        count = max(
            result["metrics"]["by_category"].get(category, {}).get("queries", 0) for result in results
        )
        cells = [f"{CATEGORY_LABELS.get(category, category)}（`{category}`）", str(count)]
        for result in results:
            stats = result["metrics"]["by_category"].get(category, {})
            cells.append(_fmt_pct(stats.get("hit@1", 0.0)))
            cells.append(f"{stats.get('mrr', 0.0):.3f}")
        lines.append("| " + " | ".join(cells) + " |")
    lines.append("")
    lines.append("### 逐查询结果")
    lines.append("")
    lines.append(
        "| # | 类别 | 查询 | 相关文档 | "
        + " | ".join(f"{name} Top1（分） | {name} 首个相关排名" for name in models)
        + " |"
    )
    lines.append("| --- | --- | --- | --- | " + " | ".join("--- | ---" for _ in models) + " |")
    by_model = {result["model_short"]: {row["id"]: row for row in result["queries"]} for result in results}
    for query in dataset["queries"]:
        cells = [
            query["id"],
            CATEGORY_LABELS.get(query["category"], query["category"]),
            query["query"],
            ", ".join(f"`{doc_id}`" for doc_id in query["relevant"]),
        ]
        for name in models:
            row = by_model[name][query["id"]]
            cells.append(f"`{row['top1']['id']}`（{row['top1']['score']:.3f}）")
            cells.append(str(row["first_relevant_rank"]))
        lines.append("| " + " | ".join(cells) + " |")
    lines.append("")
    lines.append(
        "> 排名为 1 即 Hit@1；Hit@3 表示首个相关文档进入前 3；Recall@3 为前 3 中命中的相关文档比例；MRR 为首个相关文档排名的倒数均值。"
    )
    return "\n".join(lines)


def _worker(args: argparse.Namespace) -> int:
    dataset = load_dataset(args.dataset)
    result = evaluate_model(
        args.model[0],
        dataset,
        runs=args.runs,
        single_runs=args.single_runs,
        offline=args.offline,
    )
    text = json.dumps(result, ensure_ascii=False, indent=2)
    if args.json_out:
        args.json_out.parent.mkdir(parents=True, exist_ok=True)
        args.json_out.write_text(text + "\n", encoding="utf-8")
    else:
        print(text)
    return 0


def _orchestrator(args: argparse.Namespace) -> int:
    dataset = load_dataset(args.dataset)
    models = args.model or CANDIDATE_MODELS
    results: list[dict[str, Any]] = []
    with tempfile.TemporaryDirectory(prefix="feedstock-embedding-eval-") as tmp:
        for model in models:
            out_path = Path(tmp) / (model.replace("/", "__") + ".json")
            command = [
                sys.executable,
                str(Path(__file__).resolve()),
                "--model",
                model,
                "--json-out",
                str(out_path),
                "--dataset",
                str(args.dataset),
                "--runs",
                str(args.runs),
                "--single-runs",
                str(args.single_runs),
            ]
            if args.offline:
                command.append("--offline")
            completed = subprocess.run(command, capture_output=True, text=True)
            if completed.returncode != 0 or not out_path.exists():
                sys.stderr.write(completed.stdout)
                sys.stderr.write(completed.stderr)
                raise SystemExit(f"evaluation failed for {model} (exit {completed.returncode})")
            results.append(json.loads(out_path.read_text(encoding="utf-8")))

    print(render_markdown(results, dataset))
    if args.json_out:
        args.json_out.parent.mkdir(parents=True, exist_ok=True)
        payload = {
            "dataset": {
                "path": str(args.dataset),
                "description": dataset.get("description"),
                "documents": len(dataset["documents"]),
                "queries": len(dataset["queries"]),
            },
            "results": results,
        }
        args.json_out.write_text(json.dumps(payload, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    return 0


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--model", action="append", help="model to evaluate; repeat for several; default: both candidates")
    parser.add_argument("--dataset", type=Path, default=DEFAULT_DATASET)
    parser.add_argument("--runs", type=int, default=10, help="repetitions for batch latency (default 10)")
    parser.add_argument("--single-runs", type=int, default=30, help="repetitions for single query latency (default 30)")
    parser.add_argument("--offline", action="store_true", help="only use models already in the cache (HF_HUB_OFFLINE=1)")
    parser.add_argument("--json-out", type=Path, help="write the full JSON result (orchestrator or single worker)")
    args = parser.parse_args(argv)
    if args.runs < 1 or args.single_runs < 1:
        parser.error("--runs and --single-runs must be positive")
    if args.model and len(args.model) == 1:
        return _worker(args)
    return _orchestrator(args)


if __name__ == "__main__":
    raise SystemExit(main())
