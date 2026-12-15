"""Embedding service: readiness, inference serialization and L2 normalization."""

from __future__ import annotations

import math
import threading
from typing import Any

from .backends import EmbeddingBackend
from .errors import unavailable_error


def normalize_vector(vector: list[float], dimension: int) -> list[float]:
    """Return a unit-norm copy of vector; reject wrong shapes and non-finite data."""
    if len(vector) != dimension:
        raise ValueError("vector dimension mismatch")
    norm_sq = math.fsum(float(value) * float(value) for value in vector)
    if not math.isfinite(norm_sq) or norm_sq <= 0.0:
        raise ValueError("vector has an invalid norm")
    norm = math.sqrt(norm_sq)
    normalized = [float(value) / norm for value in vector]
    if not all(math.isfinite(value) for value in normalized):
        raise ValueError("vector contains non-finite components")
    return normalized


class EmbeddingService:
    """Owns one backend and the readiness flag exposed by /healthz."""

    def __init__(self, backend: EmbeddingBackend) -> None:
        self._backend = backend
        self._ready = False
        self._lock = threading.Lock()

    @property
    def ready(self) -> bool:
        return self._ready

    @property
    def model_id(self) -> str:
        return self._backend.model_id

    @property
    def model_version(self) -> str:
        return self._backend.model_version

    @property
    def dimension(self) -> int:
        return self._backend.dimension

    def load(self) -> None:
        """Load the model. Readiness flips only after a successful load."""
        self._backend.load()
        self._ready = True

    def health(self) -> dict[str, Any]:
        return {
            "status": "ok",
            "model_id": self.model_id,
            "model_version": self.model_version,
            "dimension": self.dimension,
        }

    def embed(self, texts: list[str]) -> list[list[float]]:
        if not self._ready:
            raise unavailable_error()
        # Serialize inference: one CPU model per container, and fastembed/ORT
        # throughput is dominated by the model anyway. Health checks stay
        # responsive because callers run this in a worker thread.
        with self._lock:
            vectors = self._backend.embed(texts)
            if len(vectors) != len(texts):
                raise ValueError("backend returned a different number of vectors than texts")
            return [normalize_vector(vector, self.dimension) for vector in vectors]

    def close(self) -> None:
        with self._lock:
            self._backend.close()
