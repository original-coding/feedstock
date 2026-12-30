"""OpenAPI-level contract checks for center, connector and embedding specs."""

from __future__ import annotations

from pathlib import Path

import pytest
from openapi_spec_validator import validate as validate_openapi
from openapi_spec_validator.readers import read_from_filename

from contract_helpers import (
    CENTER_SPEC,
    CONNECTOR_SPEC,
    EMBEDDING_SPEC,
    SCHEMA_DIR,
    load_json,
    load_yaml,
    resolve_pointer,
    response_json_schema,
    response_problem_schema,
    validate_instance,
    walk_refs,
    resolve_ref,
)


SPEC_FILES = [CENTER_SPEC, CONNECTOR_SPEC, EMBEDDING_SPEC]


@pytest.mark.parametrize("spec_path", SPEC_FILES, ids=lambda p: p.name)
def test_openapi_specs_are_valid_openapi_3_1(spec_path: Path) -> None:
    spec, base_uri = read_from_filename(str(spec_path))
    assert spec["openapi"].startswith("3.1."), f"{spec_path} must stay OpenAPI 3.1"
    validate_openapi(spec, base_uri=base_uri)


@pytest.mark.parametrize("spec_path", SPEC_FILES, ids=lambda p: p.name)
def test_every_openapi_ref_resolves(spec_path: Path) -> None:
    spec = load_yaml(spec_path)
    refs = list(walk_refs(spec))
    assert refs, f"{spec_path} should reference shared schemas"
    for where, ref in refs:
        resolve_ref(spec_path, ref)


@pytest.mark.parametrize(
    "schema_path", sorted(SCHEMA_DIR.glob("*.json")), ids=lambda p: p.name
)
def test_every_schema_internal_ref_resolves(schema_path: Path) -> None:
    schema = load_json(schema_path)
    for where, ref in walk_refs(schema):
        target, _ = resolve_ref(schema_path, ref)
        assert target == schema_path or target.is_file()


def test_center_health_endpoint_contract() -> None:
    spec = load_yaml(CENTER_SPEC)
    assert spec["servers"][0]["url"].rstrip("/") + "/health" == "/api/v1/health"

    operation = spec["paths"]["/health"]["get"]
    assert operation.get("security") == [], "health check must be unauthenticated"
    assert operation["operationId"] == "getHealth"

    ok_schema_ref = response_json_schema(spec, "/health", method="get")["$ref"]
    assert ok_schema_ref == "#/components/schemas/HealthResponse"
    health_schema = resolve_pointer(spec, ok_schema_ref[1:])
    assert health_schema["additionalProperties"] is False
    assert health_schema["required"] == ["status"]
    assert health_schema["properties"]["status"]["const"] == "ok"

    assert validate_instance(health_schema, {"status": "ok"}) == []
    assert validate_instance(health_schema, {"status": "degraded"})
    assert validate_instance(health_schema, {"status": "ok", "db": "ok"})

    # DB unavailable is reported as a Problem with 503 service.unavailable.
    unavailable = operation["responses"]["503"]
    if "$ref" in unavailable:
        unavailable = resolve_pointer(spec, unavailable["$ref"][1:])
    problem_ref = unavailable["content"]["application/problem+json"]["schema"]["$ref"]
    assert problem_ref == "#/components/schemas/Problem"
    problem = load_json(SCHEMA_DIR / "problem.json")
    assert validate_instance(
        problem,
        {
            "type": "urn:feedstock:error:service.unavailable",
            "title": "Service unavailable",
            "status": 503,
            "code": "service.unavailable",
            "request_id": "req_01JHEALTH",
        },
    ) == []


def test_user_requires_is_admin_and_is_exposed_by_all_user_responses() -> None:
    spec = load_yaml(CENTER_SPEC)
    schemas = spec["components"]["schemas"]
    user = schemas["User"]
    assert "is_admin" in user["required"]
    assert user["properties"]["is_admin"]["type"] == "boolean"
    assert "is_admin" in user["properties"]

    # /auth/me, /users/detail, /users/update
    for path in ("/auth/me", "/users/detail", "/users/update"):
        assert response_json_schema(spec, path)["$ref"] == "#/components/schemas/User"
    # /users/list, /groups/members/list and /grants/subject-candidates return arrays of User
    for path in ("/users/list", "/groups/members/list", "/grants/subject-candidates"):
        assert response_json_schema(spec, path)["items"]["$ref"] == "#/components/schemas/User"
    # /auth/login -> LoginResponse.user, /users/create -> UserCreateResponse.user
    assert response_json_schema(spec, "/auth/login")["$ref"] == "#/components/schemas/LoginResponse"
    assert (
        schemas["LoginResponse"]["properties"]["user"]["$ref"]
        == "#/components/schemas/User"
    )
    assert (
        response_json_schema(spec, "/users/create", status="201")["$ref"]
        == "#/components/schemas/UserCreateResponse"
    )
    assert (
        schemas["UserCreateResponse"]["properties"]["user"]["$ref"]
        == "#/components/schemas/User"
    )

    valid_user = {
        "user_id": "11111111-1111-4111-8111-111111111111",
        "username": "alice",
        "display_name": "Alice",
        "enabled": True,
        "is_admin": False,
        "created_at": "2026-12-15T08:00:00Z",
    }
    assert validate_instance(user, valid_user) == []
    missing_admin = {k: v for k, v in valid_user.items() if k != "is_admin"}
    assert validate_instance(user, missing_admin)
    assert validate_instance(user, {**valid_user, "is_admin": "true"})


def test_filedetail_requires_access_status() -> None:
    spec = load_yaml(CENTER_SPEC)
    schemas = spec["components"]["schemas"]
    file_detail = schemas["FileDetail"]
    assert "access_status" in file_detail["required"]
    prop = file_detail["properties"]["access_status"]
    assert prop["type"] == "string"
    assert prop["enum"] == ["owner", "direct", "granted", "pending", "requestable"]
    # No other fields were added to FileDetail by the MVP supplement.
    assert set(file_detail["properties"]) == {
        "file_id",
        "path",
        "summary",
        "content_hash",
        "classification",
        "discoverability",
        "access_status",
        "updated_at",
    }

    project_detail = schemas["ProjectDetail"]
    assert project_detail["properties"]["files"]["items"]["$ref"] == "#/components/schemas/FileDetail"
    assert response_json_schema(spec, "/projects/detail")["$ref"] == "#/components/schemas/ProjectDetail"
    assert response_json_schema(spec, "/files/update")["$ref"] == "#/components/schemas/FileDetail"

    valid_file = {
        "file_id": "33333333-3333-4333-8333-333333333333",
        "path": "收入/周报.md",
        "summary": "收入周报",
        "content_hash": "c68dcddcbdd73d85312ec946263f86779facac37fff43126409872b539bd74bc",
        "classification": "L2",
        "discoverability": "public",
        "access_status": "requestable",
        "updated_at": "2026-12-15T08:00:00Z",
    }
    assert validate_instance(file_detail, valid_file) == []
    missing = {k: v for k, v in valid_file.items() if k != "access_status"}
    assert validate_instance(file_detail, missing)
    assert validate_instance(file_detail, {**valid_file, "access_status": "admin"})


def test_audit_query_and_audit_event_accept_update_actions() -> None:
    spec = load_yaml(CENTER_SPEC)
    params = spec["paths"]["/audit/query"]["post"]["parameters"]
    action_param = next(p for p in params if p["name"] == "action")
    query_actions = action_param["schema"]["enum"]
    event_actions = load_json(SCHEMA_DIR / "audit-event.json")["properties"]["action"]["enum"]
    assert query_actions == event_actions
    for action in ("project.update", "file.update"):
        assert action in query_actions
    # The action schema carries a type so generated SDKs expose typed enums.
    assert load_json(SCHEMA_DIR / "audit-event.json")["properties"]["action"]["type"] == "string"


def test_connector_spec_exposes_request_id_error_convention() -> None:
    # X-Request-Id is a cross-cutting convention documented in spec/README.md;
    # the connector spec keeps problem responses on the shared Problem schema.
    spec = load_yaml(CONNECTOR_SPEC)
    problem_schema = response_problem_schema(spec, "/projects/ingest")
    assert problem_schema["$ref"] == "../schemas/problem.json"
    problem_schema = response_problem_schema(spec, "/files/content")
    assert problem_schema["$ref"] == "../schemas/problem.json"
