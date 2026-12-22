"""Problem Details examples and the error-code table stay in sync."""

from __future__ import annotations

import json
import re

from contract_helpers import (
    FIXTURE_DIR,
    SPEC_DIR,
    load_json,
    validate_instance,
    validator_for,
)

ERRORS_DOC = SPEC_DIR / "errors.md"
PROBLEM_SCHEMA = load_json(SPEC_DIR / "schemas" / "problem.json")

EXPECTED_CODES = {
    "auth.login_required",
    "auth.invalid_credentials",
    "auth.password_change_required",
    "auth.token_invalid",
    "auth.token_expired",
    "auth.account_disabled",
    "pat.expired",
    "auth.forbidden",
    "access.denied",
    "resource.not_found",
    "validation.failed",
    "version.unsupported",
    "connector.credential_invalid",
    "connector.offline",
    "connector.conflict",
    "connector.certificate_unavailable",
    "connector.certificate_san_not_allowed",
    "ingest.empty_files",
    "ingest.invalid_snapshot",
    "ingest.hash_mismatch",
    "ingest.classification_change",
    "ingest.unsupported_classification",
    "grant.invalid_state",
    "grant.expired",
    "ticket.invalid",
    "ticket.expired",
    "ticket.used",
    "service.unavailable",
    "internal.error",
}


def _error_table() -> dict[str, int]:
    text = ERRORS_DOC.read_text(encoding="utf-8")
    rows = re.findall(r"^\| `([a-z][a-z0-9_]*(?:\.[a-z][a-z0-9_]*)+)` \| (\d{3}) \|", text, re.M)
    assert rows, "error table not found in spec/errors.md"
    table: dict[str, int] = {}
    for code, status in rows:
        assert code not in table, f"duplicate error code {code}"
        table[code] = int(status)
    return table


def _documented_example() -> dict:
    text = ERRORS_DOC.read_text(encoding="utf-8")
    match = re.search(r"```json\n(.*?)\n```", text, re.S)
    assert match, "problem example not found in spec/errors.md"
    return json.loads(match.group(1))


def test_error_table_covers_stable_codes() -> None:
    table = _error_table()
    assert set(table) == EXPECTED_CODES
    assert all(400 <= status <= 599 for status in table.values())
    for code, status in table.items():
        assert re.fullmatch(r"[a-z][a-z0-9_]*(?:\.[a-z][a-z0-9_]*)+", code)
        assert status in {401, 403, 404, 409, 422, 500, 503}


def test_documented_problem_example_matches_schema_and_table() -> None:
    example = _documented_example()
    assert validate_instance(PROBLEM_SCHEMA, example) == []
    table = _error_table()
    assert example["code"] in table
    assert example["status"] == table[example["code"]]
    assert example["type"] == f"urn:feedstock:error:{example['code']}"
    assert example["instance"] == example["request_id"]
    # The fixture mirrors the documented example so schema tests exercise it too.
    fixture = load_json(FIXTURE_DIR / "positive" / "problem" / "ticket-invalid.json")
    assert fixture == example


def test_all_problem_fixtures_match_error_table() -> None:
    table = _error_table()
    for fixture in sorted((FIXTURE_DIR / "positive" / "problem").glob("*.json")):
        if fixture.name == "ticket-invalid.json":
            continue
        problem = load_json(fixture)
        assert problem["code"] in table, fixture.name
        assert problem["status"] == table[problem["code"]], fixture.name
        assert problem["type"] == f"urn:feedstock:error:{problem['code']}", fixture.name
        if "instance" in problem:
            assert problem["instance"] == problem["request_id"], fixture.name


def test_problem_error_items_allow_optional_code() -> None:
    problem = {
        "type": "urn:feedstock:error:validation.failed",
        "title": "Validation failed",
        "status": 422,
        "code": "validation.failed",
        "request_id": "req_01J",
        "errors": [{"field": "texts", "message": "invalid", "code": "invalid_text"}],
    }
    assert validate_instance(PROBLEM_SCHEMA, problem) == []
    assert validate_instance(PROBLEM_SCHEMA, {**problem, "errors": [{"field": "x"}]})
    assert validate_instance(PROBLEM_SCHEMA, {**problem, "errors": []}) == []


def test_problem_fixtures_never_leak_sensitive_fields() -> None:
    forbidden_keys = {"password", "token", "credential", "stack", "sql", "texts"}
    for fixture in sorted((FIXTURE_DIR / "positive" / "problem").glob("*.json")):
        problem = load_json(fixture)
        assert not (forbidden_keys & set(problem)), fixture.name
        # No embedding request text is echoed in error fixtures.
        assert "收入周报" not in json.dumps(problem, ensure_ascii=False), fixture.name


def test_certificate_error_codes_and_problem_fixtures() -> None:
    """部署 CA 未启用与 SAN 越界使用稳定错误码，并给出字段级 SAN 定位。"""
    table = _error_table()
    assert table["connector.certificate_unavailable"] == 503
    assert table["connector.certificate_san_not_allowed"] == 422

    unavailable = load_json(
        FIXTURE_DIR / "positive" / "problem" / "connector-certificate-unavailable.json"
    )
    assert unavailable["code"] == "connector.certificate_unavailable"
    assert unavailable["status"] == 503
    assert unavailable["type"] == "urn:feedstock:error:connector.certificate_unavailable"
    assert validate_instance(PROBLEM_SCHEMA, unavailable) == []

    san = load_json(
        FIXTURE_DIR / "positive" / "problem" / "connector-certificate-san-not-allowed.json"
    )
    assert san["code"] == "connector.certificate_san_not_allowed"
    assert san["status"] == 422
    assert san["type"] == "urn:feedstock:error:connector.certificate_san_not_allowed"
    assert validate_instance(PROBLEM_SCHEMA, san) == []
    assert san["errors"], "SAN 越界响应应带 errors[] 定位"
    assert all(
        item["field"].startswith("subject_alt_names") for item in san["errors"]
    )
    assert {item["code"] for item in san["errors"]} <= {
        "center_identity",
        "reserved_name",
        "not_allowed",
    }
