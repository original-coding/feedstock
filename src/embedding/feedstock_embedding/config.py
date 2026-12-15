"""Service configuration and contract limits.

All knobs come from environment variables so the same image can run locally,
in Compose and in tests. Contract limits (batch size, text length) may only be
tightened by configuration, never raised above the v1 contract.
"""

from __future__ import annotations

import os
from dataclasses import dataclass
from typing import Mapping

# v1 contract limits (see notes/implementation.md §2.5 and spec/openapi/embedding-v1.yaml)
MAX_BATCH_LIMIT = 64
MAX_TEXT_LEN_LIMIT = 4096

FASTEMBED_BACKEND = "fastembed"
DETERMINISTIC_BACKEND = "deterministic"

DEFAULT_MODEL = "BAAI/bge-small-zh-v1.5"
DEFAULT_MODEL_VERSION_SUFFIX = "-1"
DEFAULT_DETERMINISTIC_MODEL_ID = "deterministic/hash-v1"
DEFAULT_DETERMINISTIC_MODEL_VERSION = "deterministic-hash-v1"

DEFAULT_HOST = "0.0.0.0"
DEFAULT_PORT = 8080
DEFAULT_MAX_BODY_BYTES = 4 * 1024 * 1024
DEFAULT_LOG_LEVEL = "INFO"

_ALLOWED_LOG_LEVELS = {"DEBUG", "INFO", "WARNING", "ERROR", "CRITICAL"}


def _int_env(env: Mapping[str, str], name: str, default: int, minimum: int, maximum: int) -> int:
    raw = env.get(name)
    if raw is None or raw.strip() == "":
        return default
    try:
        value = int(raw.strip())
    except ValueError:
        raise ValueError(f"{name} must be an integer") from None
    if not minimum <= value <= maximum:
        raise ValueError(f"{name} must be between {minimum} and {maximum}, got {value}")
    return value


@dataclass(frozen=True)
class Settings:
    """Resolved runtime configuration."""

    host: str = DEFAULT_HOST
    port: int = DEFAULT_PORT
    backend: str = FASTEMBED_BACKEND
    model: str = DEFAULT_MODEL
    model_id: str = ""
    model_version: str = ""
    cache_dir: str = ""
    max_batch: int = MAX_BATCH_LIMIT
    max_text_len: int = MAX_TEXT_LEN_LIMIT
    max_body_bytes: int = DEFAULT_MAX_BODY_BYTES
    log_level: str = DEFAULT_LOG_LEVEL

    def __post_init__(self) -> None:
        backend = self.backend.strip().lower()
        if backend not in {FASTEMBED_BACKEND, DETERMINISTIC_BACKEND}:
            raise ValueError(
                f"EMBEDDING_BACKEND must be '{FASTEMBED_BACKEND}' or '{DETERMINISTIC_BACKEND}'"
            )
        object.__setattr__(self, "backend", backend)

        model = self.model.strip() or DEFAULT_MODEL
        object.__setattr__(self, "model", model)

        if not self.host.strip():
            raise ValueError("EMBEDDING_HOST must not be empty")
        if not 1 <= self.port <= 65535:
            raise ValueError("EMBEDDING_PORT must be between 1 and 65535")
        if not 1 <= self.max_batch <= MAX_BATCH_LIMIT:
            raise ValueError(f"EMBEDDING_MAX_BATCH must be between 1 and {MAX_BATCH_LIMIT}")
        if not 1 <= self.max_text_len <= MAX_TEXT_LEN_LIMIT:
            raise ValueError(
                f"EMBEDDING_MAX_TEXT_LEN must be between 1 and {MAX_TEXT_LEN_LIMIT}"
            )
        if self.max_body_bytes < 1:
            raise ValueError("EMBEDDING_MAX_BODY_BYTES must be positive")

        cache_dir = self.cache_dir.strip()
        if not cache_dir:
            cache_dir = os.path.join(os.environ.get("HF_HOME") or "/models", "fastembed")
        object.__setattr__(self, "cache_dir", cache_dir)

        # Model identity is what callers persist with every vector. The
        # deterministic test backend gets its own identity so test vectors can
        # never be mistaken for real-model vectors.
        model_id = self.model_id.strip()
        if not model_id:
            model_id = (
                DEFAULT_DETERMINISTIC_MODEL_ID
                if backend == DETERMINISTIC_BACKEND
                else model
            )
        object.__setattr__(self, "model_id", model_id)

        model_version = self.model_version.strip()
        if not model_version:
            if backend == DETERMINISTIC_BACKEND:
                model_version = DEFAULT_DETERMINISTIC_MODEL_VERSION
            else:
                model_version = f"{model.rsplit('/', 1)[-1]}{DEFAULT_MODEL_VERSION_SUFFIX}"
        object.__setattr__(self, "model_version", model_version)

        log_level = (self.log_level or DEFAULT_LOG_LEVEL).strip().upper()
        if log_level not in _ALLOWED_LOG_LEVELS:
            raise ValueError(
                "EMBEDDING_LOG_LEVEL must be one of " + ", ".join(sorted(_ALLOWED_LOG_LEVELS))
            )
        object.__setattr__(self, "log_level", log_level)

    @classmethod
    def from_env(cls, env: Mapping[str, str] | None = None) -> "Settings":
        source = os.environ if env is None else env
        cache_dir = source.get("EMBEDDING_CACHE_DIR", "").strip()
        if not cache_dir:
            cache_dir = os.path.join(source.get("HF_HOME") or "/models", "fastembed")
        return cls(
            host=source.get("EMBEDDING_HOST", DEFAULT_HOST),
            port=_int_env(source, "EMBEDDING_PORT", DEFAULT_PORT, 1, 65535),
            backend=source.get("EMBEDDING_BACKEND", FASTEMBED_BACKEND),
            model=source.get("EMBEDDING_MODEL", DEFAULT_MODEL),
            model_id=source.get("EMBEDDING_MODEL_ID", ""),
            model_version=source.get("EMBEDDING_MODEL_VERSION", ""),
            cache_dir=cache_dir,
            max_batch=_int_env(source, "EMBEDDING_MAX_BATCH", MAX_BATCH_LIMIT, 1, MAX_BATCH_LIMIT),
            max_text_len=_int_env(
                source, "EMBEDDING_MAX_TEXT_LEN", MAX_TEXT_LEN_LIMIT, 1, MAX_TEXT_LEN_LIMIT
            ),
            max_body_bytes=_int_env(
                source,
                "EMBEDDING_MAX_BODY_BYTES",
                DEFAULT_MAX_BODY_BYTES,
                1,
                64 * 1024 * 1024,
            ),
            log_level=source.get("EMBEDDING_LOG_LEVEL", DEFAULT_LOG_LEVEL),
        )
