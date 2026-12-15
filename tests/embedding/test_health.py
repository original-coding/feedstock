"""GET /healthz: readiness reporting before and after the model loads."""

from __future__ import annotations

from fastapi.testclient import TestClient

from conftest import GatedBackend, wait_ready


def test_healthz_reports_deterministic_model_metadata(deterministic_client):
    response = deterministic_client.get("/healthz")

    assert response.status_code == 200
    assert response.headers["content-type"].startswith("application/json")
    assert response.json() == {
        "status": "ok",
        "model_id": "deterministic/hash-v1",
        "model_version": "deterministic-hash-v1",
        "dimension": 64,
    }


def test_healthz_returns_503_problem_before_model_is_loaded():
    from feedstock_embedding.app import create_app

    backend = GatedBackend()
    with TestClient(create_app(backend=backend)) as client:
        assert backend.load_attempted.wait(5), "background load never started"

        response = client.get("/healthz")

        assert response.status_code == 503
        assert response.headers["content-type"].startswith("application/problem+json")
        body = response.json()
        assert body["status"] == 503
        assert body["code"] == "service.unavailable"
        assert body["type"] == "urn:feedstock:error:service.unavailable"
        assert body["request_id"]
        assert body["instance"] == body["request_id"]

        backend.release.set()
        ready = wait_ready(client)
        assert ready.json()["model_id"] == "gate/model"
        assert ready.json()["dimension"] == 4


def test_healthz_stays_unavailable_when_model_load_fails():
    from feedstock_embedding.app import create_app

    backend = GatedBackend(fail=True)
    with TestClient(create_app(backend=backend)) as client:
        assert backend.load_attempted.wait(5)
        backend.release.set()
        assert backend.load_finished.wait(5)

        response = client.get("/healthz")

        assert response.status_code == 503
        assert response.json()["code"] == "service.unavailable"
