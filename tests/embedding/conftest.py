"""Shared fixtures and helpers for the embedding service tests."""

from __future__ import annotations

import json
import os
import threading
import time
from pathlib import Path
from typing import Any

import pytest
from fastapi.testclient import TestClient


def wait_ready(client: TestClient, timeout: float = 15.0) -> Any:
    """Poll /healthz until the model is loaded (or fail with the last response)."""
    deadline = time.monotonic() + timeout
    last = None
    while time.monotonic() < deadline:
        last = client.get("/healthz")
        if last.status_code == 200:
            return last
        time.sleep(0.02)
    raise AssertionError(
        f"embedding service did not become ready in {timeout}s: "
        f"status={getattr(last, 'status_code', None)} body={getattr(last, 'text', None)}"
    )


def parse_json_lines(text: str) -> list[dict[str, Any]]:
    """Parse JSON-lines log output, ignoring non-JSON lines (e.g. uvicorn)."""
    events: list[dict[str, Any]] = []
    for line in text.splitlines():
        line = line.strip()
        if not line.startswith("{"):
            continue
        try:
            payload = json.loads(line)
        except json.JSONDecodeError:
            continue
        if isinstance(payload, dict):
            events.append(payload)
    return events


class GatedBackend:
    """Backend whose load() blocks until the test releases the gate."""

    def __init__(self, *, fail: bool = False) -> None:
        self.model_id = "gate/model"
        self.model_version = "gate-v1"
        self.dimension = 4
        self.load_attempted = threading.Event()
        self.load_finished = threading.Event()
        self.release = threading.Event()
        self._fail = fail

    def load(self) -> None:
        self.load_attempted.set()
        self.release.wait(15)
        try:
            if self._fail:
                raise RuntimeError("model load failed: /secret/internal/path")
        finally:
            self.load_finished.set()

    def embed(self, texts: list[str]) -> list[list[float]]:
        return [[1.0, 0.0, 0.0, 0.0] for _ in texts]

    def close(self) -> None:
        pass


class FailingEmbedBackend:
    """Backend that reports ready but fails during inference."""

    def __init__(self, secret: str) -> None:
        self.model_id = "failing/model"
        self.model_version = "failing-v1"
        self.dimension = 4
        self._secret = secret

    def load(self) -> None:
        pass

    def embed(self, texts: list[str]) -> list[list[float]]:
        raise RuntimeError(f"inference exploded while handling: {self._secret}")

    def close(self) -> None:
        pass


@pytest.fixture
def deterministic_settings(monkeypatch: pytest.MonkeyPatch):
    """Settings using the deterministic test backend (64 dimensions)."""
    monkeypatch.setenv("EMBEDDING_BACKEND", "deterministic")
    from feedstock_embedding.config import Settings

    return Settings.from_env()


@pytest.fixture
def deterministic_client(deterministic_settings):
    from feedstock_embedding.app import create_app

    with TestClient(create_app(settings=deterministic_settings)) as client:
        wait_ready(client)
        yield client


@pytest.fixture(scope="session")
def real_model_cache_dir() -> str:
    """Return the fastembed cache dir when the default model is already cached.

    The real-model tests never download models on their own: run
    ``uv run python -m feedstock_embedding.predownload`` first (or let the
    Docker build populate ``/models``).
    """
    from feedstock_embedding.config import Settings

    settings = Settings.from_env()
    cache_dir = Path(settings.cache_dir)
    model_dir = cache_dir / "models--Qdrant--bge-small-zh-v1.5"
    if not model_dir.is_dir():
        pytest.skip(
            "real embedding model is not cached; run "
            "`uv run python -m feedstock_embedding.predownload` first "
            f"(looked in {model_dir})"
        )
    return str(cache_dir)


@pytest.fixture(scope="session")
def real_client(real_model_cache_dir: str):
    """Session-scoped client backed by the real bge-small-zh model."""
    from feedstock_embedding.app import create_app
    from feedstock_embedding.config import Settings

    previous = os.environ.get("HF_HUB_OFFLINE")
    os.environ["HF_HUB_OFFLINE"] = "1"
    settings = Settings(backend="fastembed", cache_dir=real_model_cache_dir)
    try:
        with TestClient(create_app(settings=settings)) as client:
            wait_ready(client, timeout=120)
            yield client
    finally:
        if previous is None:
            os.environ.pop("HF_HUB_OFFLINE", None)
        else:
            os.environ["HF_HUB_OFFLINE"] = previous
