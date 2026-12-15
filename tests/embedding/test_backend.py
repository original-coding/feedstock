"""Deterministic test backend and service normalization/readiness units."""

from __future__ import annotations

import math

import pytest

from feedstock_embedding.backends import DeterministicBackend
from feedstock_embedding.errors import ProblemError
from feedstock_embedding.service import EmbeddingService, normalize_vector


def _backend() -> DeterministicBackend:
    return DeterministicBackend(model_id="deterministic/hash-v1", model_version="deterministic-hash-v1")


def test_deterministic_backend_is_stable_and_input_sensitive():
    first = _backend()
    second = _backend()

    vectors_a = first.embed(["收入周报", "项目计划", "收入周报"])
    vectors_b = second.embed(["收入周报", "项目计划"])

    assert first.dimension == 64
    assert len(vectors_a) == 3
    assert all(len(vector) == 64 for vector in vectors_a)
    assert all(math.isfinite(value) for vector in vectors_a for value in vector)
    assert all(-1.0 <= value <= 1.0 for vector in vectors_a for value in vector)
    assert vectors_a[0] == vectors_a[2]
    assert vectors_a[0] != vectors_a[1]
    assert vectors_a[0] == vectors_b[0]
    assert vectors_a[1] == vectors_b[1]


def test_normalize_vector_returns_unit_vector():
    assert normalize_vector([3.0, 4.0], 2) == pytest.approx([0.6, 0.8])
    normalized = normalize_vector([1.0, 2.0, 2.0], 3)
    assert normalized == pytest.approx([1 / 3, 2 / 3, 2 / 3])
    assert math.fsum(value * value for value in normalized) == pytest.approx(1.0)


@pytest.mark.parametrize(
    "vector,dimension",
    [
        ([0.0, 0.0], 2),
        ([1.0, 2.0], 3),
        ([float("nan"), 1.0], 2),
        ([float("inf"), 1.0], 2),
    ],
)
def test_normalize_vector_rejects_invalid_vectors(vector, dimension):
    with pytest.raises(ValueError):
        normalize_vector(vector, dimension)


def test_service_is_unavailable_until_loaded():
    service = EmbeddingService(_backend())
    assert not service.ready
    assert service.dimension == 64

    with pytest.raises(ProblemError) as raised:
        service.embed(["收入"])
    assert raised.value.code == "service.unavailable"
    assert raised.value.status == 503

    service.load()
    assert service.ready
    vectors = service.embed(["收入", "回款"])
    assert len(vectors) == 2
    assert all(abs(math.sqrt(math.fsum(v * v for v in vector)) - 1.0) < 1e-9 for vector in vectors)
    assert service.health() == {
        "status": "ok",
        "model_id": "deterministic/hash-v1",
        "model_version": "deterministic-hash-v1",
        "dimension": 64,
    }
