"""Fixed snapshot-hash vectors (sha256-jcs-v1) and canonicalization checks.

The Go center and the TypeScript connector execute the same fixture; this file
is the independent Python check that the fixture itself is self-consistent and
that the documented canonicalization rules produce the expected hashes.
"""

from __future__ import annotations

import hashlib
import json
import re

import rfc8785

from contract_helpers import FIXTURE_VECTORS, SPEC_DIR, load_json, validator_for


def _canonicalize(vector_input: dict) -> dict:
    project = vector_input["project"]
    files = vector_input["files"]
    return {
        "project": {
            "name": project["name"],
            "summary": project["summary"],
            # tags sorted by UTF-8 byte order; duplicates preserved.
            "tags": sorted(project["tags"], key=lambda tag: tag.encode("utf-8")),
        },
        "files": [
            {
                "path": file["path"],
                "content_hash": file["content_hash"],
                "summary": file["summary"],
                "classification": file["classification"],
            }
            # files sorted by path UTF-8 byte order.
            for file in sorted(files, key=lambda file: file["path"].encode("utf-8"))
        ],
    }


def _jcs_bytes(value: object) -> bytes:
    return rfc8785.dumps(value)


def _snapshot_hash(canonical_snapshot: dict) -> tuple[str, str]:
    canonical_json = _jcs_bytes(canonical_snapshot).decode("utf-8")
    digest = hashlib.sha256(canonical_json.encode("utf-8")).hexdigest()
    return canonical_json, digest


def _load_vectors() -> list[dict]:
    document = load_json(FIXTURE_VECTORS)
    return document["vectors"]


def test_vector_fixture_structure_and_ids() -> None:
    document = load_json(FIXTURE_VECTORS)
    assert document["algorithm"] == "sha256-jcs-v1"
    vectors = document["vectors"]
    assert [vector["id"] for vector in vectors] == ["snapshot-v1-alpha", "snapshot-v1-cn"]
    for vector in vectors:
        assert set(vector) >= {
            "id",
            "input",
            "canonical_snapshot",
            "canonical_json",
            "snapshot_hash",
        }
        assert re.fullmatch(r"[a-f0-9]{64}", vector["snapshot_hash"])


def test_vectors_canonicalize_and_hash_as_documented() -> None:
    for vector in _load_vectors():
        canonical = _canonicalize(vector["input"])
        assert canonical == vector["canonical_snapshot"], vector["id"]
        canonical_json, digest = _snapshot_hash(canonical)
        assert canonical_json == vector["canonical_json"], vector["id"]
        assert json.loads(canonical_json) == canonical, vector["id"]
        assert digest == vector["snapshot_hash"], vector["id"]


def test_vectors_are_order_independent() -> None:
    for vector in _load_vectors():
        original = vector["input"]
        shuffled = {
            "files": list(reversed(original["files"])),
            "project": {
                "tags": list(reversed(original["project"]["tags"])),
                "summary": original["project"]["summary"],
                "name": original["project"]["name"],
            },
        }
        canonical_json, digest = _snapshot_hash(_canonicalize(shuffled))
        assert canonical_json == vector["canonical_json"], vector["id"]
        assert digest == vector["snapshot_hash"], vector["id"]


def test_vectors_are_valid_snapshot_manifests() -> None:
    validator = validator_for("snapshot-manifest")
    for vector in _load_vectors():
        manifest = {
            "schema_version": "1",
            "snapshot_hash_algorithm": "sha256-jcs-v1",
            "snapshot_hash": vector["snapshot_hash"],
            "project": vector["canonical_snapshot"]["project"],
            "files": vector["canonical_snapshot"]["files"],
        }
        assert not list(validator.iter_errors(manifest)), vector["id"]


def test_vector_hashes_match_canonicalization_doc() -> None:
    text = (SPEC_DIR / "canonicalization.md").read_text(encoding="utf-8")
    documented = dict(
        re.findall(r"\|\s*`(snapshot-v1-[a-z]+)`\s*\|[^|]*\|\s*`([a-f0-9]{64})`\s*\|", text)
    )
    actual = {vector["id"]: vector["snapshot_hash"] for vector in _load_vectors()}
    assert documented == actual


def test_duplicate_tags_are_preserved_and_unicode_is_not_escaped() -> None:
    snapshot = _canonicalize(
        {
            "project": {
                "name": "运营周会",
                "summary": "公司级运营管理周会材料",
                "tags": ["收入", "b", "a", "收入"],
            },
            "files": [
                {
                    "path": "项目/计划.md",
                    "content_hash": "cd4ea86b9970bb75027415964654401a1e04e7b95c325051f505b555e419bac1",
                    "summary": "项目计划",
                    "classification": "L1",
                },
                {
                    "path": "docs/a.md",
                    "content_hash": "b6a98d9ce9a2d9149288fa3df42d377c3e42737afdcdaf714e33c0a100b51060",
                    "summary": "Alpha doc",
                    "classification": "L1",
                },
                {
                    "path": "收入/周报.md",
                    "content_hash": "c68dcddcbdd73d85312ec946263f86779facac37fff43126409872b539bd74bc",
                    "summary": "收入周报",
                    "classification": "L2",
                },
            ],
        }
    )
    assert snapshot["project"]["tags"] == ["a", "b", "收入", "收入"]
    assert [file["path"] for file in snapshot["files"]] == [
        "docs/a.md",
        "收入/周报.md",
        "项目/计划.md",
    ]
    canonical_json, digest = _snapshot_hash(snapshot)
    assert "运营周会" in canonical_json
    assert "\\u" not in canonical_json
    assert re.fullmatch(r"[a-f0-9]{64}", digest)
