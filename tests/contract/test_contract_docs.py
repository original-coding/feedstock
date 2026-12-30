"""Documentation and entry-point checks for the contract additions."""

from __future__ import annotations

import os
import re

from contract_helpers import ROOT, SPEC_DIR

README = SPEC_DIR / "README.md"
VERSIONING = SPEC_DIR / "versioning.md"
CONTRACT_DESIGN = ROOT / "docs" / "design" / "systems" / "contract.md"
EMBEDDING_DESIGN = ROOT / "docs" / "design" / "systems" / "embedding.md"
CONTRACT_CHECK = ROOT / "scripts" / "contract-check.sh"


def test_spec_readme_documents_health_embedding_and_request_id() -> None:
    text = README.read_text(encoding="utf-8")
    # health check and its operational purpose
    assert "/api/v1/health" in text
    assert "运维" in text
    assert '{"status":"ok"}' in text
    assert "503" in text and "service.unavailable" in text
    # embedding internal contract entry and network/auth boundary
    assert "openapi/embedding-v1.yaml" in text
    assert "仅内部网络" in text and "无认证" in text
    assert "embedding-request.json" in text
    assert "embedding-response.json" in text
    assert "embedding-health.json" in text
    # X-Request-Id convention
    assert "X-Request-Id" in text
    assert r"^[A-Za-z0-9_.-]{1,128}$" in text
    assert "request_id" in text and "instance" in text
    # contract-check entry point
    assert "scripts/contract-check.sh" in text


def test_versioning_mentions_embedding_payload_versions() -> None:
    text = VERSIONING.read_text(encoding="utf-8")
    assert "embedding" in text.lower()
    assert "schema_version" in text


def test_design_docs_record_decided_embedding_facts() -> None:
    embedding = EMBEDDING_DESIGN.read_text(encoding="utf-8")
    assert "BAAI/bge-small-zh-v1.5" in embedding
    assert "spec/openapi/embedding-v1.yaml" in embedding
    assert "仅内部网络" in embedding or "内部 HTTP" in embedding
    assert "模型尚未锁定" not in embedding

    contract = CONTRACT_DESIGN.read_text(encoding="utf-8")
    assert "embedding-v1.yaml" in contract
    assert "User.is_admin" in contract
    assert "FileDetail.access_status" in contract
    assert "contract-check.sh" in contract
    assert "X-Request-Id" in contract


def test_contract_check_script_entrypoint() -> None:
    assert CONTRACT_CHECK.is_file(), "scripts/contract-check.sh is missing"
    assert os.access(CONTRACT_CHECK, os.X_OK), "scripts/contract-check.sh must be executable"
    text = CONTRACT_CHECK.read_text(encoding="utf-8")
    assert "set -euo pipefail" in text
    assert "CONTRACT_SKIP_IMPL" in text
    assert "pytest" in text
    assert "src/core/canonical" in text
    assert "src/internal/connector" in text
    assert "tests/contract" in text
    # Clear failure instructions when implementation targets are not merged yet.
    assert "CONTRACT_SKIP_IMPL=1" in text
