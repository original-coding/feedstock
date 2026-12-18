"""Internal embedding-service contract (spec/openapi/embedding-v1.yaml)."""

from __future__ import annotations

import math

from contract_helpers import (
    EMBEDDING_SPEC,
    FIXTURE_DIR,
    SCHEMA_DIR,
    load_contract_schema,
    load_json,
    load_yaml,
    resolve_pointer,
    validate_instance,
)

REQUEST_FIELDS = {"schema_version", "texts"}
RESPONSE_FIELDS = {"schema_version", "model_id", "model_version", "dimension", "vectors"}
HEALTH_FIELDS = {"status", "model_id", "model_version", "dimension"}
EMBEDDING_ERRORS = {
    422: "validation.failed",
    503: "service.unavailable",
    500: "internal.error",
}


def _spec() -> dict:
    return load_yaml(EMBEDDING_SPEC)


def _problem_response(spec: dict, path: str, method: str, status: str) -> dict:
    response = spec["paths"][path][method]["responses"][status]
    if "$ref" in response:
        response = resolve_pointer(spec, response["$ref"][1:])
    return response


def test_embedding_openapi_is_internal_and_unauthenticated() -> None:
    spec = _spec()
    assert spec.get("security") == [], "embedding service must be unauthenticated (internal network only)"
    assert not spec.get("components", {}).get("securitySchemes")
    assert set(spec["paths"]) == {"/healthz", "/v1/embed"}

    info_text = "".join(str(value) for value in [spec["info"].get("title", ""), spec["info"].get("description", "")])
    assert "内部网络" in info_text
    assert "无认证" in info_text

    for path, method in (("/healthz", "get"), ("/v1/embed", "post")):
        operation = spec["paths"][path][method]
        assert operation.get("security") == [], path
        parameters = operation.get("parameters", [])
        assert not any(param.get("in") == "header" for param in parameters), path


def test_embedding_endpoints_and_error_responses() -> None:
    spec = _spec()
    health = spec["paths"]["/healthz"]["get"]
    assert health["operationId"] == "getEmbeddingHealth"
    assert health["responses"]["200"]["content"]["application/json"]["schema"]["$ref"] == "../schemas/embedding-health.json"
    assert "503" in health["responses"]

    embed = spec["paths"]["/v1/embed"]["post"]
    assert embed["operationId"] == "embedTexts"
    assert embed["requestBody"]["required"] is True
    request_ref = embed["requestBody"]["content"]["application/json"]["schema"]["$ref"]
    assert request_ref == "../schemas/embedding-request.json"
    assert embed["responses"]["200"]["content"]["application/json"]["schema"]["$ref"] == "../schemas/embedding-response.json"

    for status, code in EMBEDDING_ERRORS.items():
        response = _problem_response(spec, "/v1/embed", "post", str(status))
        schema_ref = response["content"]["application/problem+json"]["schema"]["$ref"]
        assert schema_ref == "../schemas/problem.json"
        assert code in response["description"], f"{status} response should name {code}"
        # The documented error code is part of the stable error table.
        problem = load_json(SCHEMA_DIR / "problem.json")
        assert validate_instance(
            problem,
            {
                "type": f"urn:feedstock:error:{code}",
                "title": "Error",
                "status": status,
                "code": code,
                "request_id": "req_01JEMBED",
            },
        ) == []


def test_embedding_schema_field_sets_match_the_contract() -> None:
    request = load_contract_schema("embedding-request")
    assert set(request["properties"]) == REQUEST_FIELDS
    assert set(request["required"]) == REQUEST_FIELDS
    assert request["additionalProperties"] is False

    response = load_contract_schema("embedding-response")
    assert set(response["properties"]) == RESPONSE_FIELDS
    assert set(response["required"]) == RESPONSE_FIELDS
    assert response["additionalProperties"] is False

    health = load_contract_schema("embedding-health")
    assert set(health["properties"]) == HEALTH_FIELDS
    assert set(health["required"]) == HEALTH_FIELDS
    assert health["additionalProperties"] is False
    # The health endpoint is operational and intentionally has no schema_version.
    assert "schema_version" not in health["properties"]

    texts = request["properties"]["texts"]
    assert texts["minItems"] == 1
    assert texts["maxItems"] == 64
    assert texts["items"]["minLength"] == 1
    assert texts["items"]["maxLength"] == 4096

    assert request["properties"]["schema_version"]["const"] == "1"
    assert response["properties"]["schema_version"]["const"] == "1"
    assert health["properties"]["status"]["const"] == "ok"
    assert health["properties"]["dimension"]["type"] == "integer"
    assert health["properties"]["dimension"]["minimum"] == 1
    assert response["properties"]["dimension"]["minimum"] == 1


def _check_pair(request: dict, response: dict) -> list[str]:
    """Cross-field rules that JSON Schema cannot express."""
    problems: list[str] = []
    texts = request["texts"]
    vectors = response["vectors"]
    if response["schema_version"] != request["schema_version"]:
        problems.append("schema_version mismatch")
    if len(vectors) != len(texts):
        problems.append("vectors length must equal texts length")
    for index, vector in enumerate(vectors):
        if len(vector) != response["dimension"]:
            problems.append(f"vector[{index}] length {len(vector)} != dimension {response['dimension']}")
        norm = math.sqrt(sum(component * component for component in vector))
        if not math.isclose(norm, 1.0, rel_tol=0, abs_tol=1e-6):
            problems.append(f"vector[{index}] is not L2-normalized (norm={norm})")
    return problems


def test_positive_embedding_fixtures_satisfy_cross_field_rules() -> None:
    request = load_json(FIXTURE_DIR / "positive" / "embedding-request" / "two-texts.json")
    response = load_json(FIXTURE_DIR / "positive" / "embedding-response" / "two-vectors.json")
    assert _check_pair(request, response) == []
    assert validate_instance(load_contract_schema("embedding-request"), request) == []
    assert validate_instance(load_contract_schema("embedding-response"), response) == []

    for fixture in sorted((FIXTURE_DIR / "positive" / "embedding-response").glob("*.json")):
        candidate = load_json(fixture)
        for index, vector in enumerate(candidate["vectors"]):
            assert len(vector) == candidate["dimension"], f"{fixture.name}: vector[{index}]"
            norm = math.sqrt(sum(component * component for component in vector))
            assert math.isclose(norm, 1.0, rel_tol=0, abs_tol=1e-6), f"{fixture.name}: vector[{index}]"


def test_cross_field_violations_are_detected() -> None:
    request = load_json(FIXTURE_DIR / "positive" / "embedding-request" / "two-texts.json")
    response = load_json(FIXTURE_DIR / "positive" / "embedding-response" / "two-vectors.json")
    assert _check_pair(request, {**response, "vectors": response["vectors"][:1]})
    assert _check_pair(request, {**response, "vectors": [[0.6, 0.8], [0.0, 0.0, 0.6, 0.8]]})
    assert _check_pair(request, {**response, "vectors": [[0.6, 0.6, 0.0, 0.0], [0.0, 0.0, 0.6, 0.8]]})


def test_health_fixture_and_error_payloads_validate() -> None:
    health_schema = load_contract_schema("embedding-health")
    health = load_json(FIXTURE_DIR / "positive" / "embedding-health" / "ok.json")
    assert validate_instance(health_schema, health) == []
    assert health["status"] == "ok"
    assert isinstance(health["dimension"], int) and health["dimension"] > 0
    assert validate_instance(health_schema, {"status": "ok", "model_id": "m", "model_version": "v", "dimension": 1}) == []
    assert validate_instance(health_schema, {**health, "status": "loading"})


def test_embedding_errors_do_not_echo_input_text() -> None:
    spec = _spec()
    description = spec["info"]["description"] + spec["paths"]["/v1/embed"]["post"].get("description", "")
    assert "不记录" in description or "不回显" in description
    # Error fixtures must not contain an example request text.
    for fixture in sorted((FIXTURE_DIR / "positive" / "problem").glob("*.json")):
        if "embedding" not in fixture.name and fixture.name != "validation-failed.json":
            continue
        payload = load_json(fixture)
        assert "收入周报" not in str(payload)
        assert '"texts"' not in str(payload)
