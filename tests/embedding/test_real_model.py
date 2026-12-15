"""Real-model behaviour (BAAI/bge-small-zh-v1.5 through fastembed).

These tests only run when the model is already in the fastembed cache; run
``uv run python -m feedstock_embedding.predownload`` first. They never download.
"""

from __future__ import annotations

import math

import pytest

pytestmark = pytest.mark.real_model


def _norm(vector: list[float]) -> float:
    return math.sqrt(math.fsum(value * value for value in vector))


def _cosine(left: list[float], right: list[float]) -> float:
    return math.fsum(a * b for a, b in zip(left, right)) / (_norm(left) * _norm(right))


def _embed(client, texts: list[str]) -> list[list[float]]:
    response = client.post("/v1/embed", json={"schema_version": "1", "texts": texts})
    assert response.status_code == 200, response.text
    body = response.json()
    assert len(body["vectors"]) == len(texts)
    return body["vectors"]


def _closest(query_vector: list[float], docs: list[str], doc_vectors: list[list[float]]) -> str:
    scored = sorted(
        ((_cosine(query_vector, vector), doc) for doc, vector in zip(docs, doc_vectors)),
        key=lambda item: item[0],
        reverse=True,
    )
    return scored[0][1]


def test_real_model_identity_from_healthz(real_client):
    health = real_client.get("/healthz")
    assert health.status_code == 200
    assert health.json() == {
        "status": "ok",
        "model_id": "BAAI/bge-small-zh-v1.5",
        "model_version": "bge-small-zh-v1.5-1",
        "dimension": 512,
    }


def test_real_model_chinese_similarity_prefers_related_document(real_client):
    texts = ["收入", "收入周报", "项目计划"]
    income, income_weekly, project_plan = _embed(real_client, texts)

    for vector in (income, income_weekly, project_plan):
        assert len(vector) == 512
        assert abs(_norm(vector) - 1.0) < 1e-6

    related = _cosine(income, income_weekly)
    unrelated = _cosine(income, project_plan)
    assert related > unrelated + 0.1, (related, unrelated)


def test_real_model_synonym_and_abbreviation_queries(real_client):
    docs = [
        "收入周报：本周回款与收入进展",
        "项目计划：里程碑与人员安排",
        "运营周会纪要：本周收入、回款与人员安排",
        "研发知识库：接口设计与部署规范",
    ]
    queries = ["回款", "周会"]
    doc_vectors = _embed(real_client, docs)
    query_vectors = _embed(real_client, queries)

    assert _closest(query_vectors[0], docs, doc_vectors) == docs[0]  # 回款 -> 收入周报
    assert _closest(query_vectors[1], docs, doc_vectors) == docs[2]  # 周会 -> 运营周会纪要


def test_real_model_english_identifier_and_mixed_queries(real_client):
    docs = [
        "服务网关：API gateway 路由与限流配置",
        "值班手册：on-call 轮值与故障升级流程",
        "容器平台：K8s 集群扩容与节点运维",
        "项目计划：Q3 里程碑与人员安排",
    ]
    queries = ["API gateway", "on-call", "K8s 集群扩容"]
    doc_vectors = _embed(real_client, docs)
    query_vectors = _embed(real_client, queries)

    assert _closest(query_vectors[0], docs, doc_vectors) == docs[0]
    assert _closest(query_vectors[1], docs, doc_vectors) == docs[1]
    assert _closest(query_vectors[2], docs, doc_vectors) == docs[2]


def test_real_model_batch_order_matches_single_requests(real_client):
    texts = ["收入周报：本周回款与收入进展", "项目计划：里程碑与人员安排", "值班手册：on-call 轮值"]
    batch = _embed(real_client, texts)
    singles = [_embed(real_client, [text])[0] for text in texts]

    for batched, single in zip(batch, singles):
        assert _cosine(batched, single) > 0.99999
        assert abs(_norm(batched) - 1.0) < 1e-6

    repeated = _embed(real_client, ["收入周报：本周回款与收入进展"])
    assert _cosine(repeated[0], batch[0]) > 0.99999
