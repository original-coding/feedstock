"""Error mapping, request IDs and minimal-disclosure logging."""

from __future__ import annotations

import re
import time

from fastapi.testclient import TestClient

from conftest import FailingEmbedBackend, GatedBackend, parse_json_lines, wait_ready

_GENERATED_REQUEST_ID = re.compile(r"^req_[0-9a-f]{32}$")


def _requests_for(events, path):
    return [event for event in events if event.get("event") == "request" and event.get("path") == path]


def test_embed_returns_503_while_model_is_not_ready():
    from feedstock_embedding.app import create_app

    backend = GatedBackend()
    with TestClient(create_app(backend=backend)) as client:
        assert backend.load_attempted.wait(5)

        response = client.post(
            "/v1/embed", json={"schema_version": "1", "texts": ["不会回显的文本-0d1e"]}
        )

        assert response.status_code == 503
        assert response.headers["content-type"].startswith("application/problem+json")
        body = response.json()
        assert body["code"] == "service.unavailable"
        assert body["type"] == "urn:feedstock:error:service.unavailable"
        assert body["detail"] == "Embedding model is not ready."
        assert "不会回显的文本-0d1e" not in response.text

        backend.release.set()
        wait_ready(client)
        ok = client.post("/v1/embed", json={"schema_version": "1", "texts": ["ready"]})
        assert ok.status_code == 200
        assert ok.json()["vectors"] == [[1.0, 0.0, 0.0, 0.0]]


def test_internal_error_is_problem_json_without_leaking_details(capsys):
    from feedstock_embedding.app import create_app

    secret = "内部异常机密-9c2e"
    backend = FailingEmbedBackend(secret)
    with TestClient(create_app(backend=backend)) as client:
        wait_ready(client)
        response = client.post("/v1/embed", json={"schema_version": "1", "texts": [secret]})

    assert response.status_code == 500
    assert response.headers["content-type"].startswith("application/problem+json")
    body = response.json()
    assert body["code"] == "internal.error"
    assert body["type"] == "urn:feedstock:error:internal.error"
    assert body["status"] == 500
    assert body["detail"] == "Internal server error."
    assert body["request_id"]
    assert response.headers["X-Request-Id"] == body["request_id"]
    assert secret not in response.text
    assert "inference exploded" not in response.text

    captured = capsys.readouterr()
    assert secret not in captured.out
    assert secret not in captured.err
    assert "inference exploded" not in captured.out
    assert "inference exploded" not in captured.err

    events = parse_json_lines(captured.out)
    requests = _requests_for(events, "/v1/embed")
    assert len(requests) == 1
    assert requests[0]["status"] == 500
    assert requests[0]["error_code"] == "internal.error"
    assert requests[0]["level"] == "ERROR"
    assert requests[0]["request_id"] == body["request_id"]


def test_request_logs_contain_metadata_but_never_text(capsys, deterministic_settings):
    from feedstock_embedding.app import create_app

    secret_text = "机密文本-不应出现在日志-1a2b"
    with TestClient(create_app(settings=deterministic_settings)) as client:
        wait_ready(client)
        response = client.post(
            "/v1/embed",
            json={"schema_version": "1", "texts": [secret_text]},
            headers={"X-Request-Id": "trace-abc_123"},
        )
        assert response.status_code == 200
        client.get("/healthz")

    captured = capsys.readouterr()
    assert secret_text not in captured.out
    assert secret_text not in captured.err

    events = parse_json_lines(captured.out)
    embed_requests = _requests_for(events, "/v1/embed")
    assert len(embed_requests) == 1
    record = embed_requests[0]
    assert record["request_id"] == "trace-abc_123"
    assert record["method"] == "POST"
    assert record["status"] == 200
    assert record["texts"] == 1
    assert record["dimension"] == 64
    assert isinstance(record["duration_ms"], (int, float))
    assert record["level"] == "INFO"

    ready = [event for event in events if event.get("event") == "model_ready"]
    assert len(ready) == 1
    assert ready[0]["model_id"] == "deterministic/hash-v1"
    assert ready[0]["dimension"] == 64
    assert all("text" not in event for event in events)


def test_validation_error_logs_metadata_but_never_text(capsys, deterministic_settings):
    from feedstock_embedding.app import create_app

    marker = "校验错误机密-3f4a"
    with TestClient(create_app(settings=deterministic_settings)) as client:
        wait_ready(client)
        response = client.post(
            "/v1/embed",
            json={"schema_version": "1", "texts": [marker * 500]},
            headers={"X-Request-Id": "validation-trace-1"},
        )
        assert response.status_code == 422

    assert marker not in response.text
    captured = capsys.readouterr()
    assert marker not in captured.out
    assert marker not in captured.err

    events = parse_json_lines(captured.out)
    embed_requests = _requests_for(events, "/v1/embed")
    assert len(embed_requests) == 1
    record = embed_requests[0]
    assert record["request_id"] == "validation-trace-1"
    assert record["status"] == 422
    assert record["error_code"] == "validation.failed"
    assert record["level"] == "WARNING"
    assert "texts" not in record


def test_model_load_failure_logs_only_metadata(capsys):
    from feedstock_embedding.app import create_app

    backend = GatedBackend(fail=True)
    with TestClient(create_app(backend=backend)) as client:
        assert backend.load_attempted.wait(5)
        backend.release.set()
        assert backend.load_finished.wait(5)

        captured_out = ""
        captured_err = ""
        deadline = time.monotonic() + 5
        while time.monotonic() < deadline:
            chunk = capsys.readouterr()
            captured_out += chunk.out
            captured_err += chunk.err
            if "model_load_failed" in captured_out:
                break
            time.sleep(0.02)

        assert client.get("/healthz").status_code == 503

    assert "/secret/internal/path" not in captured_out
    assert "/secret/internal/path" not in captured_err
    events = parse_json_lines(captured_out)
    failures = [event for event in events if event.get("event") == "model_load_failed"]
    assert len(failures) == 1
    assert failures[0]["error_type"] == "RuntimeError"
    assert failures[0]["level"] == "ERROR"
    assert "error" not in failures[0]


def test_request_id_is_echoed_generated_or_replaced(deterministic_client):
    plain = deterministic_client.get("/healthz")
    generated = plain.headers["X-Request-Id"]
    assert _GENERATED_REQUEST_ID.fullmatch(generated)

    invalid = deterministic_client.get("/healthz", headers={"X-Request-Id": "bad id with spaces"})
    replaced = invalid.headers["X-Request-Id"]
    assert replaced != "bad id with spaces"
    assert _GENERATED_REQUEST_ID.fullmatch(replaced)

    accepted = deterministic_client.post(
        "/v1/embed",
        json={"schema_version": "1", "texts": ["ok"]},
        headers={"X-Request-Id": "client-trace.01"},
    )
    assert accepted.headers["X-Request-Id"] == "client-trace.01"

    failed = deterministic_client.post(
        "/v1/embed",
        json={"schema_version": "2", "texts": ["ok"]},
        headers={"X-Request-Id": "error-trace-9"},
    )
    assert failed.status_code == 422
    assert failed.headers["X-Request-Id"] == "error-trace-9"
    body = failed.json()
    assert body["request_id"] == "error-trace-9"
    assert body["instance"] == "error-trace-9"
