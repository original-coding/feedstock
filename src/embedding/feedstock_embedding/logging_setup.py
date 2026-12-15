"""Minimal-disclosure structured logging (JSON lines to stdout).

Only request metadata is logged: method, path, status, duration, text count,
dimension and error code. Request bodies, input texts, credentials and internal
exception messages are never logged.
"""

from __future__ import annotations

import json
import logging
import sys
from datetime import datetime, timezone

LOGGER_NAME = "feedstock_embedding"

# Fields allowed in a log record. Anything else passed via ``extra`` is dropped.
_ALLOWED_EXTRA = (
    "event",
    "request_id",
    "method",
    "path",
    "status",
    "duration_ms",
    "texts",
    "dimension",
    "error_code",
    "error_type",
    "backend",
    "model",
    "model_id",
    "model_version",
    "port",
    "max_batch",
    "max_text_len",
)


class JsonFormatter(logging.Formatter):
    def format(self, record: logging.LogRecord) -> str:
        payload: dict[str, object] = {
            "ts": datetime.fromtimestamp(record.created, tz=timezone.utc)
            .isoformat(timespec="milliseconds")
            .replace("+00:00", "Z"),
            "level": record.levelname,
            "logger": record.name,
            "msg": record.getMessage(),
        }
        event = getattr(record, "event", None)
        if event is not None:
            payload["event"] = event
        for key in _ALLOWED_EXTRA:
            if key == "event":
                continue
            value = getattr(record, key, None)
            if value is not None:
                payload[key] = value
        return json.dumps(payload, ensure_ascii=False, separators=(",", ":"))


def configure_logging(level: str = "INFO") -> logging.Logger:
    """Install a single JSON-lines stdout handler on the service logger."""
    logger = logging.getLogger(LOGGER_NAME)
    logger.setLevel(level.upper())
    logger.propagate = False
    handler = logging.StreamHandler(sys.stdout)
    handler.setFormatter(JsonFormatter())
    logger.handlers[:] = [handler]
    return logger
