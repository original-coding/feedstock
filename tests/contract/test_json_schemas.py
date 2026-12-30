"""JSON Schema 2020-12 validation of the shared contract schemas."""

from __future__ import annotations

from pathlib import Path

import pytest
from jsonschema import Draft202012Validator

from contract_helpers import (
    FIXTURE_DIR,
    SCHEMA_DIR,
    fixture_cases,
    load_contract_schema,
    load_json,
    schema_keys,
    validate_instance,
    validator_for,
)

EXPECTED_SCHEMAS = {
    "audit-event",
    "connector-certificate-request",
    "connector-certificate-response",
    "embedding-health",
    "embedding-request",
    "embedding-response",
    "heartbeat",
    "ingest-request",
    "ingest-result",
    "problem",
    "search-result",
    "snapshot-manifest",
    "ticket",
    "ticket-redemption",
    "ticket-redemption-request",
}


def test_schema_corpus_is_exactly_the_contracted_set() -> None:
    present = {path.stem for path in SCHEMA_DIR.glob("*.json")}
    assert present == EXPECTED_SCHEMAS


@pytest.mark.parametrize(
    "schema_path", sorted(SCHEMA_DIR.glob("*.json")), ids=lambda p: p.name
)
def test_schema_is_valid_2020_12(schema_path: Path) -> None:
    schema = load_json(schema_path)
    assert schema["$schema"] == "https://json-schema.org/draft/2020-12/schema"
    Draft202012Validator.check_schema(schema)


def test_schema_ids_are_unique() -> None:
    ids = [load_json(path)["$id"] for path in sorted(SCHEMA_DIR.glob("*.json"))]
    assert len(ids) == len(set(ids))
    assert all(value.startswith("https://feedstock.local/schemas/") for value in ids)


def test_every_schema_key_has_positive_and_negative_fixtures() -> None:
    for key in schema_keys():
        positive = list((FIXTURE_DIR / "positive" / key).glob("*.json"))
        negative = list((FIXTURE_DIR / "negative" / key).glob("*.json"))
        assert positive, f"missing positive fixtures for {key}"
        assert negative, f"missing negative fixtures for {key}"


@pytest.mark.parametrize(
    "key,fixture", fixture_cases("positive"), ids=lambda value: value.name if isinstance(value, Path) else value
)
def test_positive_fixtures_validate(key: str, fixture: Path) -> None:
    errors = list(validator_for(key).iter_errors(load_json(fixture)))
    assert not errors, "\n".join(f"{error.message}" for error in errors)


@pytest.mark.parametrize(
    "key,fixture", fixture_cases("negative"), ids=lambda value: value.name if isinstance(value, Path) else value
)
def test_negative_fixtures_are_rejected(key: str, fixture: Path) -> None:
    errors = list(validator_for(key).iter_errors(load_json(fixture)))
    assert errors, f"negative fixture {fixture} unexpectedly validates against {key}"


def test_embedding_request_boundaries() -> None:
    schema = load_contract_schema("embedding-request")
    assert validate_instance(schema, {"schema_version": "1", "texts": ["a"] * 64}) == []
    assert validate_instance(schema, {"schema_version": "1", "texts": ["a"] * 65})
    assert validate_instance(schema, {"schema_version": "1", "texts": ["a" * 4096]}) == []
    assert validate_instance(schema, {"schema_version": "1", "texts": ["a" * 4097]})


def test_embedding_response_vector_shape() -> None:
    schema = load_contract_schema("embedding-response")
    base = {
        "schema_version": "1",
        "model_id": "m",
        "model_version": "v",
        "dimension": 1,
        "vectors": [[1.0]],
    }
    assert validate_instance(schema, base) == []
    assert validate_instance(schema, {**base, "vectors": [[]]})
    assert validate_instance(schema, {**base, "vectors": [["x"]]})
    assert validate_instance(schema, {**base, "dimension": 0})
    assert validate_instance(schema, {**base, "schema_version": "2"})


def test_manifest_and_request_tag_boundaries() -> None:
    manifest = load_contract_schema("snapshot-manifest")
    valid_manifest = load_json(FIXTURE_DIR / "positive" / "snapshot-manifest" / "alpha-vector.json")
    assert validate_instance(manifest, {**valid_manifest, "project": {**valid_manifest["project"], "tags": [f"t{i}" for i in range(128)]}}) == []
    assert validate_instance(manifest, {**valid_manifest, "project": {**valid_manifest["project"], "tags": [f"t{i}" for i in range(129)]}})

    ingest = load_contract_schema("ingest-request")
    valid_ingest = load_json(FIXTURE_DIR / "positive" / "ingest-request" / "full.json")
    assert validate_instance(ingest, {**valid_ingest, "project": {**valid_ingest["project"], "tags": [f"t{i}" for i in range(10)]}}) == []
    assert validate_instance(ingest, {**valid_ingest, "project": {**valid_ingest["project"], "tags": [f"t{i}" for i in range(11)]}})


def test_search_result_page_size_boundary() -> None:
    schema = load_contract_schema("search-result")
    valid = load_json(FIXTURE_DIR / "positive" / "search-result" / "with-q.json")
    assert validate_instance(schema, {**valid, "page_size": 200}) == []
    assert validate_instance(schema, {**valid, "page_size": 201})


def test_search_result_connector_name_and_owner_are_optional_with_bounds() -> None:
    schema = load_contract_schema("search-result")
    valid = load_json(FIXTURE_DIR / "positive" / "search-result" / "with-q.json")
    card = valid["items"][0]
    assert validate_instance(schema, valid) == []

    # connector_name/connector_owner 均为可选：旧响应（缺省两者）仍合法。
    legacy = {**valid, "items": [{k: v for k, v in card.items() if k not in ("connector_name", "connector_owner")}]}
    assert validate_instance(schema, legacy) == []

    # connector_name：1..128 字符；连接器未命名时省略。
    assert validate_instance(schema, {**valid, "items": [{**card, "connector_name": "连" * 128}]}) == []
    assert validate_instance(schema, {**valid, "items": [{**card, "connector_name": "连" * 129}]})
    assert validate_instance(schema, {**valid, "items": [{**card, "connector_name": ""}]})

    # connector_owner：出现时必须是 UserRef（user_id + display_name），不允许额外字段。
    cowner = card["connector_owner"]
    assert validate_instance(schema, {**valid, "items": [{**card, "connector_owner": {"user_id": cowner["user_id"]}}]})
    assert validate_instance(schema, {**valid, "items": [{**card, "connector_owner": {**cowner, "extra": "x"}}]})
    assert validate_instance(schema, {**valid, "items": [{**card, "connector_owner": {**cowner, "display_name": ""}}]})


def test_audit_event_display_names_are_optional_with_bounds() -> None:
    schema = load_contract_schema("audit-event")
    base = load_json(FIXTURE_DIR / "positive" / "audit-event" / "allow-login.json")
    enriched = load_json(FIXTURE_DIR / "positive" / "audit-event" / "enriched-file-connector-actor.json")
    assert validate_instance(schema, base) == []
    assert validate_instance(schema, enriched) == []

    actor = base["actor"]
    resource = base["resource"]
    # 显示名：非空；connector_name 最长 128；project_name 最长 200。
    assert validate_instance(schema, {**base, "actor": {**actor, "display_name": ""}})
    assert validate_instance(schema, {**base, "actor": {**actor, "display_name": "张三"}}) == []
    assert validate_instance(schema, {**base, "actor": {**actor, "connector_name": "连" * 128}}) == []
    assert validate_instance(schema, {**base, "actor": {**actor, "connector_name": "连" * 129}})
    assert validate_instance(schema, {**base, "resource": {**resource, "display_name": ""}})
    assert validate_instance(schema, {**base, "resource": {**resource, "project_name": "项" * 200}}) == []
    assert validate_instance(schema, {**base, "resource": {**resource, "project_name": "项" * 201}})
    assert validate_instance(schema, {**base, "resource": {**resource, "connector_name": "连" * 128}}) == []
    assert validate_instance(schema, {**base, "resource": {**resource, "connector_name": "连" * 129}})
    assert validate_instance(schema, {**base, "resource": {**resource, "display_name": "项目", "extra": "x"}})
