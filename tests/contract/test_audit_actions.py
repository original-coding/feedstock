"""Audit action names stay aligned across docs, schema and OpenAPI."""

from __future__ import annotations

import re

from contract_helpers import CENTER_SPEC, FIXTURE_DIR, SCHEMA_DIR, SPEC_DIR, load_json, load_yaml

AUDIT_DOC = SPEC_DIR / "audit-actions.md"
ALLOWED_DECISIONS = {"allow", "deny", "pending", "recorded", "expired"}


def _documented_actions() -> list[tuple[str, str, str, list[str]]]:
    text = AUDIT_DOC.read_text(encoding="utf-8")
    rows = re.findall(
        r"^\| `([a-z][a-z0-9_]*\.[a-z][a-z0-9_]*)` \| (.+?) \| `([a-z_]+)` \| (.+?) \|$",
        text,
        re.M,
    )
    assert rows, "audit action table not found"
    result = []
    for action, trigger, resource_type, decisions in rows:
        result.append(
            (
                action,
                trigger.strip(),
                resource_type.strip(),
                [part.strip() for part in decisions.split("/")],
            )
        )
    return result


def _audit_event_actions() -> list[str]:
    schema = load_json(SCHEMA_DIR / "audit-event.json")
    return schema["properties"]["action"]["enum"]


def _query_actions() -> list[str]:
    spec = load_yaml(CENTER_SPEC)
    params = spec["paths"]["/audit/query"]["post"]["parameters"]
    action_param = next(param for param in params if param["name"] == "action")
    return action_param["schema"]["enum"]


def test_action_lists_match_across_docs_schema_and_openapi() -> None:
    documented = [row[0] for row in _documented_actions()]
    assert documented == _audit_event_actions()
    assert documented == _query_actions()
    assert len(documented) == len(set(documented))


def test_update_actions_are_contracted() -> None:
    rows = {row[0]: row for row in _documented_actions()}
    assert "project.update" in rows
    assert "file.update" in rows
    project_row = rows["project.update"]
    file_row = rows["file.update"]
    assert project_row[2] == "project"
    assert file_row[2] == "file"
    assert set(project_row[3]) == {"allow", "deny"}
    assert set(file_row[3]) == {"allow", "deny"}
    assert "摘要" in project_row[1] or "标签" in project_row[1]
    assert "discoverability" in project_row[1]
    assert "discoverability" in file_row[1]


def test_documented_resource_types_and_decisions_are_valid() -> None:
    event_schema = load_json(SCHEMA_DIR / "audit-event.json")
    resource_types = set(event_schema["properties"]["resource"]["properties"]["type"]["enum"])
    for action, _trigger, resource_type, decisions in _documented_actions():
        assert resource_type in resource_types, f"{action}: {resource_type}"
        assert decisions, action
        assert set(decisions) <= ALLOWED_DECISIONS, action


def test_audit_event_fixtures_use_known_actions() -> None:
    known = set(_audit_event_actions())
    for fixture in sorted((FIXTURE_DIR / "positive" / "audit-event").glob("*.json")):
        event = load_json(fixture)
        assert event["action"] in known, fixture.name
    fixture_actions = {
        load_json(path)["action"]
        for path in (FIXTURE_DIR / "positive" / "audit-event").glob("*.json")
    }
    assert {"project.update", "file.update"} <= fixture_actions


def test_audit_event_schema_has_optional_actor_username_and_group_name() -> None:
    """审计查询补充字段：actor.username（user actor）与 resource.group_name（group 资源）为可选。"""
    schema = load_json(SCHEMA_DIR / "audit-event.json")
    actor = schema["properties"]["actor"]
    assert "username" in actor["properties"]
    assert actor["properties"]["username"]["type"] == "string"
    assert "username" not in actor["required"]
    resource = schema["properties"]["resource"]
    assert "group_name" in resource["properties"]
    assert resource["properties"]["group_name"]["type"] == "string"
    assert "group_name" not in resource["required"]
