"""Download the configured model into the cache (used at image build time).

Run with ``python -m feedstock_embedding.predownload``. The model is fetched
through ``HF_ENDPOINT`` when set; the runtime image then loads it offline.
"""

from __future__ import annotations

import json
import sys

from .backends import build_backend
from .config import Settings


def main() -> int:
    try:
        settings = Settings.from_env()
    except ValueError as exc:
        print(json.dumps({"event": "config_invalid", "error": str(exc)}), file=sys.stderr)
        return 2

    backend = build_backend(settings)
    try:
        backend.load()
    except Exception as exc:  # noqa: BLE001 - report type only
        print(
            json.dumps(
                {
                    "event": "model_download_failed",
                    "backend": settings.backend,
                    "model": settings.model,
                    "error_type": type(exc).__name__,
                }
            )
        )
        return 1
    finally:
        try:
            backend.close()
        except Exception:  # noqa: BLE001
            pass

    print(
        json.dumps(
            {
                "event": "model_downloaded",
                "backend": settings.backend,
                "model": settings.model,
                "model_id": settings.model_id,
                "model_version": settings.model_version,
                "dimension": backend.dimension,
            }
        )
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
