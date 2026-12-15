"""POST /v1/embed validation, problem schema and no-echo guarantees."""

from __future__ import annotations

import json
import re

import pytest
from fastapi.testclient import TestClient

from conftest import wait_ready

MARKER = "绝密回显检测-7f3a"
_PROBLEM_KEYS = {
    "type",
    "title",
    "status",
    "detail",
    "instance",
    "code",
    "request_id",
    "errors",
}
_TYPE_PATTERN = re.compile(r"^urn:feedstock:error:[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$")
_CODE_PATTERN = re.compile(r"^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$")


def assert_problem(
    response,
    *,
    status: int,
    code: str,
    expected_field: str | None = None,
    forbidden: tuple[str, ...] = (),
):
    assert response.status_code == status
    assert response.headers["content-type"].startswith("application/problem+json")
    body = response.json()
    assert set(body) <= _PROBLEM_KEYS
    assert body["status"] == status
    assert body["code"] == code
    assert body["type"] == f"urn:feedstock:error:{code}"
    assert _TYPE_PATTERN.fullmatch(body["type"])
    assert _CODE_PATTERN.fullmatch(body["code"])
    assert body["title"]
    assert body["detail"]
    assert body["request_id"]
    assert body["instance"] == body["request_id"]
    if expected_field is not None:
        assert isinstance(body.get("errors"), list)
        fields = [entry["field"] for entry in body["errors"]]
        assert expected_field in fields, fields
        assert all(entry.get("field") and entry.get("message") for entry in body["errors"])
    for secret in forbidden:
        assert secret not in response.text
    return body


def post_embed(client, payload, **kwargs):
    return client.post("/v1/embed", json=payload, **kwargs)


INVALID_JSON_BODIES = [
    ("empty body", b"", "Request body is required."),
    ("malformed json", b'{"schema_version": "1", "texts": ["' + MARKER.encode() + b'"]', None),
    ("top-level array", json.dumps([MARKER]).encode(), None),
    ("top-level string", json.dumps(MARKER).encode(), None),
    ("top-level null", b"null", None),
    ("invalid utf-8", b'{"schema_version": "1", "texts": ["\xff"]}', None),
]


@pytest.mark.parametrize("label,body,message", INVALID_JSON_BODIES, ids=[c[0] for c in INVALID_JSON_BODIES])
def test_embed_rejects_unparseable_or_non_object_bodies(deterministic_client, label, body, message):
    response = deterministic_client.post(
        "/v1/embed", content=body, headers={"content-type": "application/json"}
    )
    parsed = assert_problem(response, status=422, code="validation.failed", expected_field="body", forbidden=(MARKER,))
    if message is not None:
        assert parsed["errors"][0]["message"] == message


INVALID_PAYLOADS = [
    ("empty texts", {"schema_version": "1", "texts": []}, "texts", ()),
    ("too many texts", {"schema_version": "1", "texts": ["x"] * 65}, "texts", ()),
    ("empty text", {"schema_version": "1", "texts": ["ok", ""]}, "texts[1]", ()),
    ("too long text", {"schema_version": "1", "texts": ["x" * 4097]}, "texts[0]", ()),
    ("marker too long text", {"schema_version": "1", "texts": [MARKER * 500]}, "texts[0]", (MARKER,)),
    ("non-string int", {"schema_version": "1", "texts": [123]}, "texts[0]", ()),
    ("non-string null", {"schema_version": "1", "texts": [None]}, "texts[0]", ()),
    ("non-string list", {"schema_version": "1", "texts": [["a"]]}, "texts[0]", ()),
    ("non-string object", {"schema_version": "1", "texts": [{"text": MARKER}]}, "texts[0]", (MARKER,)),
    ("missing texts", {"schema_version": "1"}, "texts", ()),
    ("missing schema_version", {"texts": ["ok"]}, "schema_version", ()),
    ("wrong schema_version string", {"schema_version": "2", "texts": ["ok"]}, "schema_version", ()),
    ("wrong schema_version int", {"schema_version": 1, "texts": ["ok"]}, "schema_version", ()),
    ("texts not array", {"schema_version": "1", "texts": MARKER}, "texts", (MARKER,)),
    ("unknown field", {"schema_version": "1", "texts": ["ok"], "extra": MARKER}, "extra", (MARKER,)),
]


@pytest.mark.parametrize(
    "label,payload,expected_field,forbidden",
    INVALID_PAYLOADS,
    ids=[case[0] for case in INVALID_PAYLOADS],
)
def test_embed_rejects_invalid_payloads_without_echo(
    deterministic_client, label, payload, expected_field, forbidden
):
    response = post_embed(deterministic_client, payload)
    body = assert_problem(
        response,
        status=422,
        code="validation.failed",
        expected_field=expected_field,
        forbidden=forbidden,
    )
    assert body["detail"] == "Request validation failed."


def test_embed_reports_multiple_validation_errors(deterministic_client):
    response = post_embed(
        deterministic_client,
        {"schema_version": "2", "texts": ["ok", "", 5], "extra": "x"},
    )
    body = assert_problem(response, status=422, code="validation.failed")
    fields = {entry["field"] for entry in body["errors"]}
    assert {"schema_version", "extra", "texts[1]", "texts[2]"} <= fields
    assert "ok" not in response.text


def test_embed_text_length_limit_is_configurable():
    from feedstock_embedding.app import create_app
    from feedstock_embedding.config import Settings

    settings = Settings(backend="deterministic", max_batch=2, max_text_len=8)
    with TestClient(create_app(settings=settings)) as client:
        wait_ready(client)

        assert post_embed(client, {"schema_version": "1", "texts": ["12345678", "abcdefgh"]}).status_code == 200

        too_many = post_embed(client, {"schema_version": "1", "texts": ["a", "b", "c"]})
        body = assert_problem(too_many, status=422, code="validation.failed", expected_field="texts")
        assert "at most 2" in body["errors"][0]["message"]

        too_long = post_embed(client, {"schema_version": "1", "texts": ["123456789"]})
        body = assert_problem(too_long, status=422, code="validation.failed", expected_field="texts[0]")
        assert "at most 8" in body["errors"][0]["message"]


def test_embed_rejects_oversized_request_body():
    from feedstock_embedding.app import create_app
    from feedstock_embedding.config import Settings

    settings = Settings(backend="deterministic", max_body_bytes=600)
    with TestClient(create_app(settings=settings)) as client:
        wait_ready(client)
        response = post_embed(client, {"schema_version": "1", "texts": ["x" * 1000]})
        body = assert_problem(response, status=422, code="validation.failed", expected_field="body")
        assert body["errors"][0]["message"] == "Request body is too large."
        assert "x" * 100 not in response.text
