"""FastAPI application for the feedstock embedding service.

Endpoints (internal network only, no authentication):
  GET  /healthz   readiness + model identity
  POST /v1/embed  batch text embeddings
"""

from __future__ import annotations

import asyncio
import json
import logging
import re
import time
import uuid
from contextlib import asynccontextmanager, suppress
from typing import Any

from fastapi import FastAPI, Request
from fastapi.exceptions import RequestValidationError
from fastapi.responses import JSONResponse
from starlette.concurrency import run_in_threadpool

from . import __version__
from .backends import EmbeddingBackend, build_backend
from .config import Settings
from .errors import PROBLEM_MEDIA_TYPE, ProblemError, problem_body, unavailable_error, validation_error
from .logging_setup import LOGGER_NAME, configure_logging
from .service import EmbeddingService
from .validation import validate_embed_payload

REQUEST_ID_HEADER = "X-Request-Id"
_REQUEST_ID_PATTERN = re.compile(r"^[A-Za-z0-9_.-]{1,128}$")
_logger = logging.getLogger(LOGGER_NAME)


def _new_request_id() -> str:
    return f"req_{uuid.uuid4().hex}"


def _resolve_request_id(request: Request) -> str:
    """Reuse a well-formed incoming X-Request-Id, otherwise generate one."""
    current = getattr(request.state, "request_id", None)
    if isinstance(current, str) and current:
        return current
    candidate = request.headers.get(REQUEST_ID_HEADER, "")
    if _REQUEST_ID_PATTERN.fullmatch(candidate):
        return candidate
    return _new_request_id()


def _problem_response(
    request: Request,
    code: str,
    status: int,
    *,
    detail: str | None = None,
    title: str | None = None,
    errors: list[dict[str, str]] | None = None,
) -> JSONResponse:
    request.state.error_code = code
    request_id = _resolve_request_id(request)
    body = problem_body(
        code=code,
        status=status,
        request_id=request_id,
        detail=detail,
        title=title,
        errors=errors,
    )
    response = JSONResponse(body, status_code=status, media_type=PROBLEM_MEDIA_TYPE)
    response.headers[REQUEST_ID_HEADER] = request_id
    return response


def _log_request(
    request: Request,
    status: int,
    duration_ms: float,
    *,
    error_code: str | None = None,
    error_type: str | None = None,
) -> None:
    extra: dict[str, Any] = {
        "event": "request",
        "request_id": getattr(request.state, "request_id", None),
        "method": request.method,
        "path": request.url.path,
        "status": status,
        "duration_ms": duration_ms,
    }
    texts = getattr(request.state, "texts", None)
    if texts is not None:
        extra["texts"] = texts
    dimension = getattr(request.state, "dimension", None)
    if dimension is not None:
        extra["dimension"] = dimension
    if error_code:
        extra["error_code"] = error_code
    if error_type:
        extra["error_type"] = error_type
    if status >= 500:
        _logger.error("request", extra=extra)
    elif status >= 400:
        _logger.warning("request", extra=extra)
    else:
        _logger.info("request", extra=extra)


def _parse_embed_body(body: bytes, settings: Settings) -> list[str]:
    if not body:
        raise validation_error([{"field": "body", "message": "Request body is required."}])
    try:
        payload = json.loads(body.decode("utf-8"))
    except (UnicodeDecodeError, json.JSONDecodeError, RecursionError):
        raise validation_error(
            [{"field": "body", "message": "Request body must be valid UTF-8 JSON."}]
        ) from None
    if not isinstance(payload, dict):
        raise validation_error([{"field": "body", "message": "Request body must be a JSON object."}])
    return validate_embed_payload(
        payload, max_batch=settings.max_batch, max_text_len=settings.max_text_len
    )


def create_app(
    *,
    settings: Settings | None = None,
    backend: EmbeddingBackend | None = None,
    load_on_startup: bool = True,
) -> FastAPI:
    """Build the ASGI app.

    Model loading runs in a background thread started by the lifespan so the
    server can answer /healthz with 503 while the model is still loading.
    ``backend`` and ``load_on_startup`` exist for tests.
    """
    settings = settings or Settings()
    service = EmbeddingService(backend if backend is not None else build_backend(settings))
    configure_logging(settings.log_level)

    @asynccontextmanager
    async def lifespan(app: FastAPI):
        _logger.info(
            "startup",
            extra={
                "event": "startup",
                "backend": settings.backend,
                "model": settings.model,
                "model_id": service.model_id,
                "model_version": service.model_version,
                "port": settings.port,
                "max_batch": settings.max_batch,
                "max_text_len": settings.max_text_len,
            },
        )

        async def _load() -> None:
            try:
                await asyncio.to_thread(service.load)
            except Exception as exc:  # noqa: BLE001 - report type only, never the message
                _logger.error(
                    "model_load_failed",
                    extra={
                        "event": "model_load_failed",
                        "backend": settings.backend,
                        "model": settings.model,
                        "model_id": settings.model_id,
                        "model_version": settings.model_version,
                        "error_type": type(exc).__name__,
                    },
                )
                return
            _logger.info(
                "model_ready",
                extra={
                    "event": "model_ready",
                    "backend": settings.backend,
                    "model_id": service.model_id,
                    "model_version": service.model_version,
                    "dimension": service.dimension,
                },
            )

        load_task: asyncio.Task[None] | None = None
        if load_on_startup:
            load_task = asyncio.create_task(_load())
        try:
            yield
        finally:
            if load_task is not None and not load_task.done():
                load_task.cancel()
                with suppress(asyncio.CancelledError, Exception):
                    await load_task
            with suppress(Exception):
                await asyncio.to_thread(service.close)

    app = FastAPI(
        title="feedstock-embedding",
        version=__version__,
        docs_url=None,
        redoc_url=None,
        openapi_url=None,
        lifespan=lifespan,
    )
    app.state.settings = settings
    app.state.service = service

    @app.middleware("http")
    async def request_context(request: Request, call_next):
        request.state.request_id = _resolve_request_id(request)
        started = time.perf_counter()
        try:
            response = await call_next(request)
        except ProblemError as exc:
            # Normally handled by the inner exception handler; kept here so a
            # ProblemError raised anywhere still maps to problem+json.
            duration_ms = round((time.perf_counter() - started) * 1000, 2)
            response = _problem_response(
                request,
                exc.code,
                exc.status,
                detail=exc.detail,
                title=exc.title,
                errors=exc.errors,
            )
            _log_request(request, response.status_code, duration_ms, error_code=exc.code)
            return response
        except Exception as exc:  # noqa: BLE001 - must not leak exception text
            # Catch here, before Starlette's ServerErrorMiddleware re-raises to
            # uvicorn: an exception message could contain input text and would
            # end up in the server's traceback log.
            duration_ms = round((time.perf_counter() - started) * 1000, 2)
            response = _problem_response(
                request, "internal.error", 500, detail="Internal server error."
            )
            _log_request(
                request,
                500,
                duration_ms,
                error_code="internal.error",
                error_type=type(exc).__name__,
            )
            return response
        duration_ms = round((time.perf_counter() - started) * 1000, 2)
        response.headers[REQUEST_ID_HEADER] = request.state.request_id
        _log_request(
            request,
            response.status_code,
            duration_ms,
            error_code=getattr(request.state, "error_code", None),
        )
        return response

    @app.exception_handler(ProblemError)
    async def _handle_problem(request: Request, exc: ProblemError) -> JSONResponse:
        return _problem_response(
            request,
            exc.code,
            exc.status,
            detail=exc.detail,
            title=exc.title,
            errors=exc.errors,
        )

    @app.exception_handler(RequestValidationError)
    async def _handle_request_validation(
        request: Request, exc: RequestValidationError
    ) -> JSONResponse:
        # Defensive: endpoints parse bodies manually, so this should not fire.
        # Never echo the validation input values.
        return _problem_response(
            request,
            "validation.failed",
            422,
            errors=[{"field": "body", "message": "Request validation failed."}],
        )

    @app.exception_handler(Exception)
    async def _handle_unexpected(request: Request, exc: Exception) -> JSONResponse:
        # Details stay server-side; logs record only the exception type.
        return _problem_response(request, "internal.error", 500, detail="Internal server error.")

    @app.get("/healthz")
    async def healthz(request: Request) -> JSONResponse:
        current: EmbeddingService = request.app.state.service
        if not current.ready:
            raise unavailable_error()
        return JSONResponse(current.health())

    @app.post("/v1/embed")
    async def embed(request: Request) -> JSONResponse:
        current: EmbeddingService = request.app.state.service
        if not current.ready:
            raise unavailable_error()
        body = await request.body()
        if len(body) > settings.max_body_bytes:
            raise validation_error([{"field": "body", "message": "Request body is too large."}])
        texts = _parse_embed_body(body, settings)
        request.state.texts = len(texts)
        vectors = await run_in_threadpool(current.embed, texts)
        request.state.dimension = current.dimension
        return JSONResponse(
            {
                "schema_version": "1",
                "model_id": current.model_id,
                "model_version": current.model_version,
                "dimension": current.dimension,
                "vectors": vectors,
            }
        )

    return app
