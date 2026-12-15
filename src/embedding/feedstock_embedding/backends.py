"""Embedding backends: the real fastembed model and a deterministic test double."""

from __future__ import annotations

import hashlib
import struct
from typing import Protocol, runtime_checkable

from .config import DETERMINISTIC_BACKEND, Settings

DETERMINISTIC_DIMENSION = 64


@runtime_checkable
class EmbeddingBackend(Protocol):
    """Minimal backend seam: load a model, embed texts, report identity."""

    model_id: str
    model_version: str
    dimension: int

    def load(self) -> None: ...

    def embed(self, texts: list[str]) -> list[list[float]]: ...

    def close(self) -> None: ...


class DeterministicBackend:
    """Hash-derived, L2-normalizable vectors of fixed dimension 64.

    Deterministic across runs and platforms. Only for tests: it carries its own
    model_id/model_version so its vectors can never be confused with real ones.
    """

    def __init__(self, *, model_id: str, model_version: str) -> None:
        self.model_id = model_id
        self.model_version = model_version
        self.dimension = DETERMINISTIC_DIMENSION

    def load(self) -> None:
        return None

    def embed(self, texts: list[str]) -> list[list[float]]:
        return [self._vector(text) for text in texts]

    def close(self) -> None:
        return None

    def _vector(self, text: str) -> list[float]:
        seed = hashlib.sha256(text.encode("utf-8")).digest()
        values: list[float] = []
        counter = 0
        while len(values) < self.dimension:
            block = hashlib.sha256(seed + counter.to_bytes(4, "big")).digest()
            for offset in range(0, len(block), 4):
                (raw,) = struct.unpack(">I", block[offset : offset + 4])
                values.append((raw / 0xFFFFFFFF) * 2.0 - 1.0)
                if len(values) == self.dimension:
                    break
            counter += 1
        return values


class FastEmbedBackend:
    """Real model backend powered by fastembed (ONNX Runtime, CPU)."""

    def __init__(
        self,
        *,
        model_name: str,
        cache_dir: str,
        model_id: str,
        model_version: str,
    ) -> None:
        self.model_name = model_name
        self.cache_dir = cache_dir
        self.model_id = model_id
        self.model_version = model_version
        self.dimension = 0
        self._embedder = None

    def load(self) -> None:
        # Imported lazily so deterministic tests and image health probes do not
        # pay the onnxruntime/tokenizers import cost.
        from fastembed import TextEmbedding

        embedder = TextEmbedding(model_name=self.model_name, cache_dir=self.cache_dir)
        dimension = int(embedder.embedding_size)
        if dimension <= 0:
            raise RuntimeError("model reported an invalid embedding dimension")
        self._embedder = embedder
        self.dimension = dimension
        # One warm-up embedding so a broken model/tokenizer fails at startup
        # instead of on the first request.
        warmup = list(embedder.embed(["warmup"]))
        if len(warmup) != 1 or len(warmup[0]) != dimension:
            raise RuntimeError("model warm-up returned an unexpected shape")

    def embed(self, texts: list[str]) -> list[list[float]]:
        if self._embedder is None:
            raise RuntimeError("model is not loaded")
        vectors: list[list[float]] = []
        for raw in self._embedder.embed(texts):
            vector = [float(value) for value in raw]
            if len(vector) != self.dimension:
                raise RuntimeError("model returned a vector with an unexpected dimension")
            vectors.append(vector)
        return vectors

    def close(self) -> None:
        self._embedder = None


def build_backend(settings: Settings) -> EmbeddingBackend:
    if settings.backend == DETERMINISTIC_BACKEND:
        return DeterministicBackend(
            model_id=settings.model_id, model_version=settings.model_version
        )
    return FastEmbedBackend(
        model_name=settings.model,
        cache_dir=settings.cache_dir,
        model_id=settings.model_id,
        model_version=settings.model_version,
    )
