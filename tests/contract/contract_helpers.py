"""Shared helpers for the feedstock contract tests.

The helpers read the contract straight from ``spec/`` and validate fixtures under
``tests/contract/fixtures``.  Nothing here re-implements the contract; the
schemas and OpenAPI documents stay the single source of truth.
"""

from __future__ import annotations

import json
from functools import lru_cache
from pathlib import Path
from typing import Any, Iterator

import yaml
from jsonschema import Draft202012Validator, FormatChecker

ROOT = Path(__file__).resolve().parents[2]
SPEC_DIR = ROOT / "spec"
SCHEMA_DIR = SPEC_DIR / "schemas"
FIXTURE_DIR = Path(__file__).resolve().parent / "fixtures"
CENTER_SPEC = SPEC_DIR / "openapi" / "center-v1.yaml"
CONNECTOR_SPEC = SPEC_DIR / "openapi" / "connector-v1.yaml"
EMBEDDING_SPEC = SPEC_DIR / "openapi" / "embedding-v1.yaml"
FIXTURE_VECTORS = SPEC_DIR / "fixtures" / "snapshot-hash-v1.json"

# Inline schemas defined in center-v1.yaml that have dedicated fixtures.
CENTER_INLINE_SCHEMAS = {
    "center-user": "User",
    "center-filedetail": "FileDetail",
    "center-health": "HealthResponse",
}


def load_json(path: Path) -> Any:
    return json.loads(path.read_text(encoding="utf-8"))


def load_yaml(path: Path) -> Any:
    return yaml.safe_load(path.read_text(encoding="utf-8"))


def schema_keys() -> list[str]:
    """All schemas that must have positive and negative fixtures."""
    keys = [p.stem for p in sorted(SCHEMA_DIR.glob("*.json"))]
    return keys + sorted(CENTER_INLINE_SCHEMAS)


def load_contract_schema(key: str) -> dict[str, Any]:
    if key in CENTER_INLINE_SCHEMAS:
        spec = load_yaml(CENTER_SPEC)
        return spec["components"]["schemas"][CENTER_INLINE_SCHEMAS[key]]
    return load_json(SCHEMA_DIR / f"{key}.json")


@lru_cache(maxsize=None)
def validator_for(key: str) -> Draft202012Validator:
    return Draft202012Validator(load_contract_schema(key), format_checker=FormatChecker())


def fixture_cases(kind: str) -> list[tuple[str, Path]]:
    """Return ``(schema_key, fixture_path)`` for ``positive`` or ``negative``."""
    cases: list[tuple[str, Path]] = []
    for key in schema_keys():
        directory = FIXTURE_DIR / kind / key
        if directory.is_dir():
            for path in sorted(directory.glob("*.json")):
                cases.append((key, path))
    return cases


def validate_instance(schema: dict[str, Any], instance: Any) -> list[str]:
    """Validate against an inline schema using the 2020-12 validator."""
    validator = Draft202012Validator(schema, format_checker=FormatChecker())
    return [error.message for error in sorted(validator.iter_errors(instance), key=str)]


def walk_refs(node: Any, where: str = "$") -> Iterator[tuple[str, str]]:
    """Yield ``(json_path, $ref)`` for every ``$ref`` in a document."""
    if isinstance(node, dict):
        for key, value in node.items():
            if key == "$ref" and isinstance(value, str):
                yield where, value
            else:
                yield from walk_refs(value, f"{where}.{key}")
    elif isinstance(node, list):
        for index, value in enumerate(node):
            yield from walk_refs(value, f"{where}[{index}]")


def resolve_pointer(document: Any, pointer: str) -> Any:
    """Resolve a JSON Pointer (e.g. ``/components/schemas/User``)."""
    if pointer in ("", "/"):
        return document
    if not pointer.startswith("/"):
        raise ValueError(f"unsupported JSON pointer: {pointer!r}")
    current = document
    for raw in pointer[1:].split("/"):
        part = raw.replace("~1", "/").replace("~0", "~")
        if isinstance(current, list):
            current = current[int(part)]
        elif isinstance(current, dict):
            current = current[part]
        else:
            raise KeyError(f"cannot resolve {part!r} in {type(current).__name__}")
    return current


def resolve_ref(source: Path, ref: str) -> tuple[Path, Any]:
    """Resolve a local/external ``$ref`` relative to ``source``.

    Returns the target document path and the referenced value.  Raises
    ``AssertionError`` with the source location when the target is missing.
    """
    file_part, _, fragment = ref.partition("#")
    target = source if file_part == "" else (source.parent / file_part).resolve()
    assert target.is_file(), f"{source}: $ref {ref!r} points to a missing file {target}"
    if target.suffix in (".yaml", ".yml"):
        document = load_yaml(target)
    else:
        document = load_json(target)
    try:
        value = resolve_pointer(document, fragment)
    except (KeyError, IndexError, ValueError, TypeError) as exc:
        raise AssertionError(f"{source}: $ref {ref!r} cannot be resolved: {exc}") from exc
    return target, value


def response_json_schema(
    spec: dict[str, Any],
    path: str,
    *,
    method: str = "post",
    status: str = "200",
) -> dict[str, Any]:
    return spec["paths"][path][method]["responses"][status]["content"]["application/json"]["schema"]


def response_problem_schema(
    spec: dict[str, Any],
    path: str,
    *,
    method: str = "post",
    status: str = "default",
) -> dict[str, Any]:
    response = spec["paths"][path][method]["responses"][status]
    if "$ref" in response:
        response = resolve_pointer(spec, response["$ref"][1:])
    return response["content"]["application/problem+json"]["schema"]
