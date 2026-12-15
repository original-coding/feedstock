"""Entrypoint: ``python -m feedstock_embedding`` starts uvicorn."""

from __future__ import annotations


def main() -> None:
    import uvicorn

    from .app import create_app
    from .config import Settings

    try:
        settings = Settings.from_env()
    except ValueError as exc:
        raise SystemExit(f"invalid embedding configuration: {exc}") from None

    app = create_app(settings=settings)
    uvicorn.run(
        app,
        host=settings.host,
        port=settings.port,
        access_log=False,
        log_level=settings.log_level.lower(),
        server_header=False,
    )


if __name__ == "__main__":
    main()
