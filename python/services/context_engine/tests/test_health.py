from fastapi.testclient import TestClient

from context_engine.app import create_app


def test_health() -> None:
    r = TestClient(create_app()).get("/health")
    assert r.status_code == 200
    assert r.json()["status"] == "ok"


def test_ready() -> None:
    r = TestClient(create_app()).get("/ready")
    assert r.status_code == 200
    assert r.json() == {"status": "ready", "checks": {}}
