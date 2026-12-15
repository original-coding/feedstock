"""POST /v1/embed happy path (deterministic backend)."""

from __future__ import annotations

import math


def norm(vector: list[float]) -> float:
    return math.sqrt(math.fsum(value * value for value in vector))


def cosine(left: list[float], right: list[float]) -> float:
    return math.fsum(a * b for a, b in zip(left, right)) / (norm(left) * norm(right))


def post_embed(client, texts, **kwargs):
    return client.post("/v1/embed", json={"schema_version": "1", "texts": texts}, **kwargs)


def test_embed_returns_contract_shape_and_unit_vector(deterministic_client):
    response = post_embed(deterministic_client, ["收入周报"])

    assert response.status_code == 200
    assert response.headers["content-type"].startswith("application/json")
    body = response.json()
    assert set(body) == {"schema_version", "model_id", "model_version", "dimension", "vectors"}
    assert body["schema_version"] == "1"
    assert body["model_id"] == "deterministic/hash-v1"
    assert body["model_version"] == "deterministic-hash-v1"
    assert body["dimension"] == 64
    assert len(body["vectors"]) == 1
    vector = body["vectors"][0]
    assert len(vector) == 64
    assert all(isinstance(value, float) for value in vector)
    assert all(math.isfinite(value) for value in vector)
    assert abs(norm(vector) - 1.0) < 1e-9


def test_embed_batch_preserves_order_and_is_deterministic(deterministic_client):
    texts = ["alpha", "beta", "alpha", "gamma", "中文-测试"]
    body = post_embed(deterministic_client, texts).json()
    vectors = body["vectors"]

    assert len(vectors) == len(texts)
    # same text -> same vector (even across positions and requests)
    assert vectors[0] == vectors[2]
    assert vectors[0] != vectors[1]
    assert vectors[1] != vectors[3]
    again = post_embed(deterministic_client, ["gamma"]).json()["vectors"][0]
    assert again == vectors[3]
    # every vector is unit norm
    assert all(abs(norm(vector) - 1.0) < 1e-9 for vector in vectors)
    # distinct inputs are not collapsed onto each other
    assert cosine(vectors[0], vectors[1]) < 0.99


def test_embed_accepts_max_batch_and_max_text_length(deterministic_client):
    texts = [f"文本-{index}" for index in range(64)]
    response = post_embed(deterministic_client, texts)
    assert response.status_code == 200
    body = response.json()
    assert len(body["vectors"]) == 64
    assert all(len(vector) == 64 for vector in body["vectors"])

    longest = "长" * 4096
    response = post_embed(deterministic_client, [longest])
    assert response.status_code == 200
    assert len(response.json()["vectors"][0]) == 64


def test_embed_accepts_single_character_and_whitespace_text(deterministic_client):
    response = post_embed(deterministic_client, ["a", " "])
    assert response.status_code == 200
    assert len(response.json()["vectors"]) == 2


def test_embed_returns_model_identity_matching_healthz(deterministic_client):
    health = deterministic_client.get("/healthz").json()
    body = post_embed(deterministic_client, ["x"]).json()

    assert body["model_id"] == health["model_id"]
    assert body["model_version"] == health["model_version"]
    assert body["dimension"] == health["dimension"]
