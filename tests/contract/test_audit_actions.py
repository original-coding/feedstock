"""Audit action names stay aligned across docs, schema and OpenAPI."""

from __future__ import annotations

import re

from contract_helpers import (
    CENTER_SPEC,
    FIXTURE_DIR,
    SCHEMA_DIR,
    SPEC_DIR,
    load_contract_schema,
    load_json,
    load_yaml,
    validate_instance,
)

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
    assert {"project.update", "file.update", "connector.certificate_issue"} <= fixture_actions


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


def _minimal_audit_event() -> dict:
    return {
        "schema_version": "1",
        "event_id": "11111111-1111-4111-8111-111111111111",
        "occurred_at": "2026-12-17T00:00:00Z",
        "actor": {"type": "user", "id": "22222222-2222-4222-8222-222222222222"},
        "action": "user.create",
        "resource": {"type": "user", "id": "33333333-3333-4333-8333-333333333333"},
        "decision": "recorded",
        "reason": "ok",
        "request_id": "req-test",
    }


def test_audit_event_schema_has_optional_network() -> None:
    """审计来源网络：network 为可选顶层对象、仅含 ip（必填、无 port 属性），不在事件级 required。"""
    schema = load_json(SCHEMA_DIR / "audit-event.json")
    assert "network" not in schema["required"]
    network = schema["properties"]["network"]
    assert network["type"] == "object"
    assert network["additionalProperties"] is False
    assert network["required"] == ["ip"]
    assert set(network["properties"]) == {"ip"}
    assert "port" not in network["properties"]
    ip = network["properties"]["ip"]
    assert ip["type"] == "string"
    assert ip["minLength"] == 2
    assert ip["maxLength"] == 45

    event_schema = load_contract_schema("audit-event")
    base = _minimal_audit_event()
    # 后台/系统事件不带 network 仍合法；HTTP 事件带 ip。
    assert validate_instance(event_schema, base) == []
    assert validate_instance(event_schema, {**base, "network": {"ip": "127.0.0.1"}}) == []
    assert validate_instance(event_schema, {**base, "network": {"ip": "::1"}}) == []
    # ip 缺失/过短/过长、携带 port 或其他额外字段均非法。
    assert validate_instance(event_schema, {**base, "network": {}})
    assert validate_instance(event_schema, {**base, "network": {"ip": "1"}})
    assert validate_instance(event_schema, {**base, "network": {"ip": "1" * 46}})
    assert validate_instance(event_schema, {**base, "network": {"ip": "127.0.0.1", "port": 54321}})
    assert validate_instance(event_schema, {**base, "network": {"ip": "127.0.0.1", "extra": 1}})


def test_connector_certificate_issue_action_is_contracted() -> None:
    """连接器证书签发：成功 allow、失败 deny，resource 为 connector。"""
    rows = {row[0]: row for row in _documented_actions()}
    assert "connector.certificate_issue" in rows
    trigger, resource_type, decisions = rows["connector.certificate_issue"][1:]
    assert resource_type == "connector"
    assert set(decisions) == {"allow", "deny"}
    assert "证书" in trigger or "签发" in trigger

    event_schema = load_contract_schema("audit-event")
    base = _minimal_audit_event()
    for decision, reason in (("allow", "ok"), ("deny", "connector.certificate_san_not_allowed")):
        event = {
            **base,
            "action": "connector.certificate_issue",
            "resource": {"type": "connector", "id": "33333333-3333-4333-8333-333333333333"},
            "decision": decision,
            "reason": reason,
        }
        assert validate_instance(event_schema, event) == [], decision
