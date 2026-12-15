"""Evaluation metric math and dataset integrity (no model inference)."""

from __future__ import annotations

import importlib.util
import sys
from pathlib import Path

import pytest

EVAL_DIR = Path(__file__).resolve().parents[2] / "src" / "embedding" / "eval"
RUN_EVAL_PATH = EVAL_DIR / "run_eval.py"


@pytest.fixture(scope="module")
def eval_module():
    spec = importlib.util.spec_from_file_location("feedstock_run_eval", RUN_EVAL_PATH)
    assert spec is not None and spec.loader is not None
    module = importlib.util.module_from_spec(spec)
    sys.modules[spec.name] = module
    spec.loader.exec_module(module)
    return module


def test_rank_documents_reports_top1_hit(eval_module):
    result = eval_module.rank_documents(
        [1.0, 0.0],
        [[0.0, 1.0], [1.0, 0.0], [0.6, 0.8]],
        ["a", "b", "c"],
        ["b"],
    )

    assert result["top1"] == {"id": "b", "score": 1.0}
    assert [entry["id"] for entry in result["top"]] == ["b", "c", "a"]
    assert result["first_relevant_rank"] == 1
    assert result["hit@1"] is True
    assert result["hit@3"] is True
    assert result["recall@3"] == 1.0
    assert result["reciprocal_rank"] == 1.0


def test_rank_documents_reports_second_place_hit(eval_module):
    result = eval_module.rank_documents(
        [1.0, 0.0],
        [[1.0, 0.0], [0.6, 0.8], [0.0, 1.0]],
        ["a", "b", "c"],
        ["b"],
    )

    assert result["top1"]["id"] == "a"
    assert result["first_relevant_rank"] == 2
    assert result["hit@1"] is False
    assert result["hit@3"] is True
    assert result["recall@3"] == 1.0
    assert result["reciprocal_rank"] == 0.5


def test_rank_documents_recall_at_3_with_multiple_relevant(eval_module):
    docs = [
        [1.0, 0.0],
        [0.8, 0.6],
        [0.6, 0.8],
        [0.5, 0.8660254],
        [-1.0, 0.0],
    ]
    result = eval_module.rank_documents(
        [1.0, 0.0], docs, ["d1", "d2", "d3", "d4", "d5"], ["d3", "d5"]
    )

    assert result["first_relevant_rank"] == 3
    assert result["hit@1"] is False
    assert result["hit@3"] is True
    assert result["recall@3"] == 0.5
    assert result["reciprocal_rank"] == pytest.approx(1 / 3)


def test_rank_documents_rejects_invalid_inputs(eval_module):
    docs = [[1.0, 0.0], [0.0, 1.0]]
    with pytest.raises(ValueError):
        eval_module.rank_documents([1.0, 0.0], docs, ["a", "b"], [])
    with pytest.raises(ValueError):
        eval_module.rank_documents([1.0, 0.0], docs, ["a", "b"], ["missing"])
    with pytest.raises(ValueError):
        eval_module.rank_documents([1.0, 0.0], docs, ["a"], ["a"])
    with pytest.raises(ValueError):
        eval_module.rank_documents([1.0, 0.0, 0.0], docs, ["a", "b"], ["a"])


def test_summarize_averages_metrics(eval_module):
    rows = [
        {"hit@1": True, "hit@3": True, "recall@3": 1.0, "reciprocal_rank": 1.0},
        {"hit@1": False, "hit@3": True, "recall@3": 0.5, "reciprocal_rank": 0.5},
    ]
    summary = eval_module.summarize(rows)

    assert summary == {
        "queries": 2,
        "hit@1": 0.5,
        "hit@3": 1.0,
        "recall@3": 0.75,
        "mrr": 0.75,
    }
    assert eval_module.summarize([])["queries"] == 0


def test_latency_stats_use_nearest_rank_percentiles(eval_module):
    stats = eval_module.latency_stats([1.0, 2.0, 3.0, 4.0, 5.0])

    assert stats["mean_ms"] == 3.0
    assert stats["p50_ms"] == 3.0
    assert stats["p95_ms"] == 5.0
    assert stats["min_ms"] == 1.0
    assert stats["max_ms"] == 5.0


def test_dataset_is_complete_and_covers_all_categories(eval_module):
    dataset = eval_module.load_dataset(EVAL_DIR / "dataset.json")

    assert len(dataset["documents"]) >= 16
    assert len(dataset["queries"]) >= 18
    categories = {query["category"] for query in dataset["queries"]}
    assert categories == {"semantic", "synonym", "identifier"}

    by_category: dict[str, int] = {}
    for query in dataset["queries"]:
        by_category[query["category"]] = by_category.get(query["category"], 0) + 1
    assert by_category["semantic"] >= 5
    assert by_category["synonym"] >= 4
    assert by_category["identifier"] >= 5


def test_dataset_loader_rejects_malformed_data(eval_module, tmp_path):
    path = tmp_path / "bad.json"
    path.write_text(
        '{"documents": [{"id": "a", "title": "t", "text": "x"}],'
        ' "queries": [{"id": "q", "query": "x", "category": "semantic", "relevant": ["missing"]}]}',
        encoding="utf-8",
    )
    with pytest.raises(ValueError, match="unknown documents"):
        eval_module.load_dataset(path)
