"""RFC 9457 problem details used by the embedding service."""

from __future__ import annotations

from typing import Any

PROBLEM_MEDIA_TYPE = "application/problem+json"

_TITLES = {
    "validation.failed": "Validation failed",
    "service.unavailable": "Service unavailable",
    "internal.error": "Internal error",
}

_DETAILS = {
    "validation.failed": "Request validation failed.",
    "service.unavailable": "Embedding service is temporarily unavailable.",
    "internal.error": "Internal server error.",
}


class ProblemError(Exception):
    """Expected failure that maps directly to a problem+json response."""

    def __init__(
        self,
        code: str,
        status: int,
        *,
        detail: str | None = None,
        title: str | None = None,
        errors: list[dict[str, str]] | None = None,
    ) -> None:
        self.code = code
        self.status = status
        self.title = title or _TITLES.get(code, "Error")
        self.detail = detail or _DETAILS.get(code, "Request failed.")
        self.errors = errors
        super().__init__(code)


def validation_error(errors: list[dict[str, str]], *, detail: str | None = None) -> ProblemError:
    return ProblemError("validation.failed", 422, detail=detail, errors=errors)


def unavailable_error(detail: str = "Embedding model is not ready.") -> ProblemError:
    return ProblemError("service.unavailable", 503, detail=detail)


def problem_body(
    *,
    code: str,
    status: int,
    request_id: str,
    detail: str | None = None,
    title: str | None = None,
    errors: list[dict[str, str]] | None = None,
) -> dict[str, Any]:
    """Build a problem body that validates against spec/schemas/problem.json."""
    body: dict[str, Any] = {
        "type": f"urn:feedstock:error:{code}",
        "title": title or _TITLES.get(code, "Error"),
        "status": status,
        "detail": detail or _DETAILS.get(code, "Request failed."),
        "instance": request_id,
        "code": code,
        "request_id": request_id,
    }
    if errors:
        body["errors"] = errors
    return body
