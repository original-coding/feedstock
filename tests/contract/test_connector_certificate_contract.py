"""部署 CA 下载与连接器 TLS 证书签发契约。

覆盖受认证签发接口、公开 CA 下载接口、SAN 策略与错误/审计约定，以及固定
部署环境变量名和信任引导指纹定义的 ADR。
"""

from __future__ import annotations

import hashlib
import re
import ssl

from contract_helpers import (
    CENTER_SPEC,
    FIXTURE_DIR,
    ROOT,
    SCHEMA_DIR,
    SPEC_DIR,
    load_json,
    load_yaml,
    validate_instance,
    response_json_schema,
    response_problem_schema,
)

ISSUE_PATH = "/connectors/certificate/issue"
CA_PATH = "/ca"
ADR = ROOT / "docs" / "adr" / "0011-deployment-ca-and-connector-enrollment.md"
AUTH_DOC = SPEC_DIR / "auth.md"


def _pem_blocks(pem: str) -> list[str]:
    return re.findall(r"-----BEGIN CERTIFICATE-----.*?-----END CERTIFICATE-----", pem, re.S)


def test_issue_operation_is_authenticated_and_ownership_scoped() -> None:
    spec = load_yaml(CENTER_SPEC)
    op = spec["paths"][ISSUE_PATH]["post"]

    assert op["operationId"] == "issueConnectorCertificate"
    # 主体只能是当前用户（access JWT 或 PAT）；不接受连接器凭据或客户端自报角色。
    assert op["security"] == [{"bearerAuth": []}]
    assert any(
        param.get("$ref") == "#/components/parameters/ConnectorId" for param in op["parameters"]
    )
    assert op["requestBody"]["required"] is True
    assert (
        op["requestBody"]["content"]["application/json"]["schema"]["$ref"]
        == "#/components/schemas/ConnectorCertificateRequest"
    )
    assert (
        response_json_schema(spec, ISSUE_PATH, status="200")["$ref"]
        == "#/components/schemas/ConnectorCertificateResponse"
    )

    for status in ("401", "403", "404", "422", "503"):
        assert (
            response_problem_schema(spec, ISSUE_PATH, status=status)["$ref"]
            == "#/components/schemas/Problem"
        ), status
    # 签发不持久化资源、不引入并发冲突或新失败码；未使用 409/413。
    assert "409" not in op["responses"]
    assert "413" not in op["responses"]

    description = op["description"]
    for needle in (
        "所有者",
        "管理员",
        "客户端自报角色",
        "connector.certificate_unavailable",
        "connector.certificate_san_not_allowed",
        "connector.certificate_issue",
        "不接收、不保存私钥",
        "不提供查询或吊销",
    ):
        assert needle in description, needle

    # 各错误状态在 operation 内写明稳定错误码，便于 15/14 消费。
    assert "resource.not_found" in op["responses"]["404"]["description"]
    assert "validation.failed" in op["responses"]["422"]["description"]
    assert "version.unsupported" in op["responses"]["422"]["description"]
    assert "connector.certificate_san_not_allowed" in op["responses"]["422"]["description"]
    assert "connector.certificate_unavailable" in op["responses"]["503"]["description"]


def test_ca_download_is_public_and_returns_pem_with_fingerprint_header() -> None:
    spec = load_yaml(CENTER_SPEC)
    op = spec["paths"][CA_PATH]["get"]

    assert op["operationId"] == "getDeploymentCa"
    assert op["security"] == [], "CA 下载必须无认证"
    assert "401" not in op["responses"]
    assert (
        response_problem_schema(spec, CA_PATH, method="get", status="503")["$ref"]
        == "#/components/schemas/Problem"
    )

    ok = op["responses"]["200"]
    assert list(ok["content"]) == ["application/pem-certificate-chain"]
    pem_schema = ok["content"]["application/pem-certificate-chain"]["schema"]
    assert pem_schema["type"] == "string"

    headers = ok["headers"]
    assert headers["X-Feedstock-CA-SHA256"]["required"] is True
    assert headers["X-Feedstock-CA-SHA256"]["schema"]["pattern"] == "^[a-f0-9]{64}$"
    assert headers["Cache-Control"]["required"] is True
    assert headers["Cache-Control"]["schema"]["const"] == "no-store"

    description = op["description"]
    for needle in ("无认证", "不含私钥", "不写审计", "SHA-256", "指纹", "X-Feedstock-CA-SHA256"):
        assert needle in description, needle

    # PEM pattern 接受单张/多张证书链，拒绝私钥块。
    ca_pem = load_json(
        FIXTURE_DIR / "positive" / "connector-certificate-response" / "issued.json"
    )["ca_certificate_pem"]
    assert validate_instance(pem_schema, ca_pem) == []
    assert validate_instance(pem_schema, ca_pem + ca_pem) == []
    assert validate_instance(pem_schema, "-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----\n")


def test_issue_request_schema_limits_sans_and_public_key() -> None:
    schema = load_json(SCHEMA_DIR / "connector-certificate-request.json")
    valid = load_json(
        FIXTURE_DIR / "positive" / "connector-certificate-request" / "connector-dns-ip.json"
    )
    assert validate_instance(schema, valid) == []

    # 8 个 SAN 是契约上限；第 9 个被拒绝。
    eight = {
        **valid,
        "subject_alt_names": [f"dns:h{i}.connector.example.internal" for i in range(8)],
    }
    assert validate_instance(schema, eight) == []
    nine = {
        **valid,
        "subject_alt_names": [f"dns:h{i}.connector.example.internal" for i in range(9)],
    }
    assert validate_instance(schema, nine)

    # SAN 语法：小写 LDH DNS、无通配符/尾点/端口；IP 字面量（非 CIDR/域名）。
    bad_sans = (
        "dns:Connector.Example.Internal",
        "dns:*.example.internal",
        "dns:connector.example.internal.",
        "dns:connector.example.internal:9443",
        "dns:connector_example.internal",
        "ip:999.1.1.1",
        "ip:not-an-ip",
        "ip:127.0.0.1/32",
        "ip:fe80::1%eth0",
        "connector.example.internal",
    )
    for bad in bad_sans:
        assert validate_instance(schema, {**valid, "subject_alt_names": [bad]}), bad

    for good in ("dns:localhost", "dns:connector.example.internal", "ip:127.0.0.1", "ip:::1", "ip:2001:db8::1"):
        assert validate_instance(schema, {**valid, "subject_alt_names": [good]}) == [], good

    # 只接受 SPKI 公钥 PEM；私钥 PEM 被拒绝；不得包含未知字段。
    private_key = "-----BEGIN PRIVATE KEY-----\n" + "A" * 80 + "\n-----END PRIVATE KEY-----\n"
    assert validate_instance(schema, {**valid, "public_key_pem": private_key})
    assert validate_instance(schema, {**valid, "private_key_pem": private_key})
    assert validate_instance(schema, {**valid, "schema_version": "2"})
    assert validate_instance(schema, {**valid, "subject_alt_names": []})


def test_validation_failed_duplicate_san_locates_repeated_index() -> None:
    """重复 SAN 的 field 定位到重复出现的索引（与中心实现一致），不是整体字段。"""
    schema = load_json(SCHEMA_DIR / "problem.json")
    duplicate = load_json(
        FIXTURE_DIR / "positive" / "problem" / "connector-certificate-validation-duplicate.json"
    )
    assert validate_instance(schema, duplicate) == []
    assert duplicate["code"] == "validation.failed"
    assert duplicate["status"] == 422
    errors = duplicate["errors"]
    assert len(errors) == 1
    assert errors[0]["field"] == "subject_alt_names[1]"
    assert errors[0]["code"] == "duplicate"
    assert "subject_alt_names[0]" in errors[0]["message"]


def test_issue_response_schema_fingerprint_is_sha256_of_der() -> None:
    schema = load_json(SCHEMA_DIR / "connector-certificate-response.json")
    valid = load_json(
        FIXTURE_DIR / "positive" / "connector-certificate-response" / "issued.json"
    )
    assert validate_instance(schema, valid) == []

    # 指纹定义：叶子证书 DER 编码的 SHA-256 小写 hex（无冒号/前缀）。
    der = ssl.PEM_cert_to_DER_cert(valid["certificate_pem"])
    assert valid["fingerprint_sha256"] == hashlib.sha256(der).hexdigest()
    assert re.fullmatch(r"[a-f0-9]{64}", valid["fingerprint_sha256"])

    # 指纹必须是规范小写、无冒号、无前缀；否则拒绝。
    fp = valid["fingerprint_sha256"]
    for bad_fp in (fp.upper(), ":".join(fp[i : i + 2] for i in range(0, 64, 2)), f"sha256:{fp}", fp[:63]):
        assert validate_instance(schema, {**valid, "fingerprint_sha256": bad_fp}), bad_fp

    # 叶子证书必须恰好一张；CA 证书/信任链可含多张。
    assert len(_pem_blocks(valid["certificate_pem"])) == 1
    assert validate_instance(
        schema,
        {**valid, "ca_certificate_pem": valid["ca_certificate_pem"] + valid["ca_certificate_pem"]},
    ) == []
    assert validate_instance(
        schema, {**valid, "certificate_pem": valid["certificate_pem"] + valid["certificate_pem"]}
    )

    private_key = "-----BEGIN PRIVATE KEY-----\n" + "A" * 80 + "\n-----END PRIVATE KEY-----\n"
    assert validate_instance(schema, {**valid, "certificate_pem": private_key})
    assert validate_instance(schema, {**valid, "ca_certificate_pem": private_key})
    assert validate_instance(schema, {**valid, "schema_version": "2"})
    assert validate_instance(schema, {**valid, "expires_at": "2027-01-17 08:00:00"})
    assert validate_instance(schema, {**valid, "extra": "x"})
    missing_ca = {key: value for key, value in valid.items() if key != "ca_certificate_pem"}
    assert validate_instance(schema, missing_ca)


def test_adr_0011_fixes_deployment_ca_and_trust_bootstrap() -> None:
    assert ADR.is_file(), "缺少 ADR 0011"
    text = ADR.read_text(encoding="utf-8")

    for needle in (
        # 部署配置环境变量名（12/13/14/15 共用）
        "CONNECTOR_CA_CERT_FILE",
        "CONNECTOR_CA_KEY_FILE",
        "CONNECTOR_CERT_TTL",
        "CONNECTOR_CERT_ALLOWED_DOMAINS",
        "CONNECTOR_CERT_ALLOWED_CIDRS",
        "CONNECTOR_CERT_MAX_SANS",
        "CENTER_EXTRA_SAN_DNS",
        "CENTER_EXTRA_SAN_IPS",
        "WEB_ORIGIN",
        "TLS_CERT_FILE",
        # 接口、状态码与错误码
        "/api/v1/connectors/certificate/issue",
        "/api/v1/ca",
        "application/pem-certificate-chain",
        "X-Feedstock-CA-SHA256",
        "connector.certificate_unavailable",
        "connector.certificate_san_not_allowed",
        "connector.certificate_issue",
        # 信任模型与边界
        "自签部署 CA",
        "组织 CA",
        "CRL",
        "OCSP",
        "name constraints",
        "DER",
        "同机",
        "中心访问主机名",
        "127.0.0.0/8",
        "::1",
        "localhost",
    ):
        assert needle in text, f"ADR 0011 缺少关键决策: {needle}"


def test_auth_doc_covers_certificate_endpoints() -> None:
    text = AUTH_DOC.read_text(encoding="utf-8")
    for needle in (
        "/api/v1/connectors/certificate/issue",
        "/api/v1/ca",
        "连接器所有者",
        "无认证",
        "SPKI",
    ):
        assert needle in text, needle
