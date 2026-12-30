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


def _resolve_component_refs(spec: dict, schema: dict) -> dict:
    """Return a copy of an inline component schema with local component ``$ref``s inlined.

    ``validate_instance`` validates standalone schemas without a component registry; inline
    schemas that reference ``#/components/schemas/...`` (e.g. UserRef) need those targets
    inlined first. The schemas resolved here are acyclic.
    """

    def resolve(node):
        if isinstance(node, dict):
            ref = node.get("$ref")
            if isinstance(ref, str) and ref.startswith("#/components/schemas/"):
                name = ref.rsplit("/", 1)[-1]
                return resolve(spec["components"]["schemas"][name])
            return {key: resolve(value) for key, value in node.items()}
        if isinstance(node, list):
            return [resolve(item) for item in node]
        return node

    return resolve(schema)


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


def test_grant_response_enrichment_is_backward_compatible() -> None:
    spec = load_yaml(CENTER_SPEC)
    schemas = spec["components"]["schemas"]
    grant = schemas["Grant"]
    assert grant["additionalProperties"] is False
    # 既有 required 不变；新增字段均为可选。
    assert grant["required"] == ["grant_id", "resources", "subject", "action", "state", "purpose", "created_at"]
    assert grant["properties"]["resources"]["items"]["$ref"] == "#/components/schemas/GrantResource"
    assert grant["properties"]["subject"]["$ref"] == "#/components/schemas/GrantSubject"
    assert grant["properties"]["created_by"]["$ref"] == "#/components/schemas/UserRef"
    assert grant["properties"]["requested_days"]["type"] == "integer"
    assert grant["properties"]["requested_days"]["minimum"] == 1
    assert grant["properties"]["requested_days"]["maximum"] == 3650
    assert "created_by" not in grant["required"]
    assert "requested_days" not in grant["required"]

    resource = schemas["GrantResource"]
    assert resource["additionalProperties"] is False
    assert resource["required"] == ["type", "id"]
    assert set(resource["properties"]) == {
        "type", "id", "project_id", "project_name", "file_path", "classification", "owner",
    }
    assert resource["properties"]["owner"]["$ref"] == "#/components/schemas/UserRef"
    assert resource["properties"]["classification"]["enum"] == ["L1", "L2"]

    subject = schemas["GrantSubject"]
    assert subject["additionalProperties"] is False
    assert subject["required"] == ["type", "id"]
    assert set(subject["properties"]) == {"type", "id", "display_name", "username"}
    assert subject["properties"]["username"]["maxLength"] == 64

    # 创建请求体不变：仍使用 ResourceRef / SubjectRef，必填项不扩大。
    create = schemas["GrantCreateRequest"]
    assert create["properties"]["resources"]["items"]["$ref"] == "#/components/schemas/ResourceRef"
    assert create["properties"]["subject"]["$ref"] == "#/components/schemas/SubjectRef"
    assert create["required"] == ["resources", "subject", "action", "purpose"]

    # list 与 create/approve/reject/revoke 的 Grant 响应共用同一 schema。
    assert response_json_schema(spec, "/grants/list")["items"]["$ref"] == "#/components/schemas/Grant"
    assert response_json_schema(spec, "/grants/create", status="201")["$ref"] == "#/components/schemas/Grant"
    for path in ("/grants/approve", "/grants/reject", "/grants/revoke"):
        assert response_json_schema(spec, path)["$ref"] == "#/components/schemas/Grant"

    grant_resolved = _resolve_component_refs(spec, grant)
    minimal_grant = {
        "grant_id": "88888888-8888-4888-8888-888888888888",
        "resources": [{"type": "project", "id": "22222222-2222-4222-8222-222222222222", "extra": "x"}],
        "subject": {"type": "user", "id": "11111111-1111-4111-8111-111111111111"},
        "action": "view",
        "state": "pending",
        "purpose": "查看项目",
        "created_at": "2026-12-15T08:00:00Z",
    }
    assert validate_instance(grant_resolved, minimal_grant)
    legacy_grant = {
        **minimal_grant,
        "resources": [{"type": "project", "id": "22222222-2222-4222-8222-222222222222"}],
    }
    assert validate_instance(grant_resolved, legacy_grant) == []
    enriched_grant = {
        **legacy_grant,
        "resources": [
            {
                "type": "file",
                "id": "33333333-3333-4333-8333-333333333333",
                "project_id": "22222222-2222-4222-8222-222222222222",
                "project_name": "2026 年度经营分析",
                "file_path": "收入/周报.md",
                "classification": "L2",
                "owner": {"user_id": "11111111-1111-4111-8111-111111111111", "display_name": "Alice"},
            }
        ],
        "subject": {"type": "user", "id": "11111111-1111-4111-8111-111111111111", "display_name": "Bob", "username": "bob"},
        "created_by": {"user_id": "11111111-1111-4111-8111-111111111111", "display_name": "Alice"},
        "requested_days": 90,
    }
    assert validate_instance(grant_resolved, enriched_grant) == []
    assert validate_instance(grant_resolved, {**enriched_grant, "requested_days": 0})
    assert validate_instance(grant_resolved, {**enriched_grant, "requested_days": 3651})


def test_grant_list_resource_filter_semantics_are_documented() -> None:
    spec = load_yaml(CENTER_SPEC)
    op = spec["paths"]["/grants/list"]["post"]
    params = {p["name"]: p for p in op["parameters"]}
    assert set(params) == {"state", "resource_type", "resource_id", "subject_type", "subject_id", "action"}

    resource_type = params["resource_type"]
    assert resource_type["schema"]["enum"] == ["project", "file"]
    assert "resource_id" in resource_type.get("description", "")

    resource_id_desc = params["resource_id"]["description"]
    # 按项目筛选（resource_type=project 或仅 resource_id）包含项目下文件级授权；
    # resource_type=file 仅按文件 resource_id 匹配；未指定类型时按 resource_id OR project_id。
    assert "resource_type=project" in resource_id_desc
    assert "resource_type=file" in resource_id_desc
    assert "project_id" in resource_id_desc
    assert "文件级授权" in resource_id_desc
    assert "resource_id=该文件" in resource_id_desc
    assert "未指定 `resource_type`" in resource_id_desc
    assert "不改变可见范围" in resource_id_desc
    # 列表描述同样说明按项目筛选包含文件级授权，且不改变权限可见范围。
    list_desc = op["description"]
    assert "按项目筛选" in list_desc and "文件级授权" in list_desc
    assert "不改变权限可见范围" in list_desc


def test_connector_name_and_optional_create_request_contract() -> None:
    spec = load_yaml(CENTER_SPEC)
    schemas = spec["components"]["schemas"]
    connector = schemas["Connector"]
    assert connector["additionalProperties"] is False
    assert "name" in connector["properties"]
    assert "name" not in connector["required"]
    assert connector["properties"]["name"]["type"] == "string"
    assert connector["properties"]["name"]["minLength"] == 1
    assert connector["properties"]["name"]["maxLength"] == 128

    create = schemas["ConnectorCreateRequest"]
    assert create["additionalProperties"] is False
    assert create.get("required", []) == []
    assert set(create["properties"]) == {"name"}
    assert create["properties"]["name"]["minLength"] == 1
    assert create["properties"]["name"]["maxLength"] == 128

    op = spec["paths"]["/connectors/create"]["post"]
    request_body = op["requestBody"]
    assert request_body["required"] is False
    assert request_body["content"]["application/json"]["schema"]["$ref"] == "#/components/schemas/ConnectorCreateRequest"

    # 列表与详情响应包含带可选 name 的 Connector。
    assert response_json_schema(spec, "/connectors/list")["items"]["$ref"] == "#/components/schemas/Connector"
    assert response_json_schema(spec, "/connectors/detail")["$ref"] == "#/components/schemas/Connector"

    # 未命名连接器响应仍合法（name 省略）；命名响应合法。
    connector_schema = _resolve_component_refs(spec, connector)
    unnamed = {
        "connector_id": "44444444-4444-4444-8444-444444444444",
        "owner": {"user_id": "11111111-1111-4111-8111-111111111111", "display_name": "Alice"},
        "online": False,
        "created_at": "2026-12-15T08:00:00Z",
    }
    assert validate_instance(connector_schema, unnamed) == []
    assert validate_instance(connector_schema, {**unnamed, "name": "财务连接器"}) == []
    assert validate_instance(connector_schema, {**unnamed, "name": "连" * 128}) == []
    assert validate_instance(connector_schema, {**unnamed, "name": "连" * 129})
    assert validate_instance(connector_schema, {**unnamed, "name": ""})
    assert validate_instance(connector_schema, {**unnamed, "name": None})
    assert validate_instance(schemas["ConnectorCreateRequest"], {"name": "财务连接器"}) == []
    assert validate_instance(schemas["ConnectorCreateRequest"], {}) == []
    assert validate_instance(schemas["ConnectorCreateRequest"], {"name": ""})
    assert validate_instance(schemas["ConnectorCreateRequest"], {"unknown": "x"})


def test_project_detail_and_search_card_expose_connector_fields() -> None:
    spec = load_yaml(CENTER_SPEC)
    schemas = spec["components"]["schemas"]
    detail = schemas["ProjectDetail"]
    assert detail["additionalProperties"] is False
    for field in ("connector_name", "connector_owner"):
        assert field in detail["properties"]
        assert field not in detail["required"]
    assert detail["properties"]["connector_owner"]["$ref"] == "#/components/schemas/UserRef"
    assert detail["properties"]["connector_name"]["maxLength"] == 128

    search = load_json(SCHEMA_DIR / "search-result.json")
    card = search["$defs"]["projectCard"]
    for field in ("connector_name", "connector_owner"):
        assert field in card["properties"]
        assert field not in card["required"]
    assert card["properties"]["connector_name"]["maxLength"] == 128
    cowner = card["properties"]["connector_owner"]
    assert cowner["additionalProperties"] is False
    assert cowner["required"] == ["user_id", "display_name"]


def test_audit_query_supports_actor_username_and_name_enrichment() -> None:
    spec = load_yaml(CENTER_SPEC)
    params = {p["name"]: p for p in spec["paths"]["/audit/query"]["post"]["parameters"]}
    assert "actor_username" in params
    actor_username = params["actor_username"]
    assert actor_username["in"] == "query"
    assert actor_username["required"] is False
    assert actor_username["schema"]["type"] == "string"
    assert actor_username["schema"]["minLength"] == 1
    assert actor_username["schema"]["maxLength"] == 64
    # 既有高级过滤保留。
    for name in ("actor_id", "resource_type", "resource_id"):
        assert name in params

    event = load_json(SCHEMA_DIR / "audit-event.json")
    actor = event["properties"]["actor"]
    resource = event["properties"]["resource"]
    assert actor["additionalProperties"] is False
    assert resource["additionalProperties"] is False
    # 新增显示名字段均为可选，不扩大 required。
    assert actor["required"] == ["type", "id"]
    assert resource["required"] == ["type"]
    for field in ("display_name", "connector_name"):
        assert field in actor["properties"]
    for field in ("display_name", "project_name", "connector_name"):
        assert field in resource["properties"]
    # 既有字段保留（兼容旧客户端）。
    for field in ("username",):
        assert field in actor["properties"]
    for field in ("id", "connector_id", "project_id", "path", "group_name"):
        assert field in resource["properties"]
