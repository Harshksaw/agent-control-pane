import platform
import socket


def _device_payload(token: str, name: str) -> dict:
    return {
        "enrollment_token": token,
        "name": name,
        "hostname": socket.gethostname(),
        "os": platform.system().lower(),
        "arch": platform.machine(),
        "agent_version": "0.1.0",
    }


async def _mint(client, admin_headers) -> str:
    response = await client.post(
        "/api/v1/enrollment-tokens", json={"labels": {"role": "test"}}, headers=admin_headers
    )
    assert response.status_code == 201
    return response.json()["token"]


async def test_enrollment_token_requires_admin(client):
    response = await client.post("/api/v1/enrollment-tokens", json={})
    assert response.status_code == 401


async def test_device_enrolls_once(client, admin_headers):
    token = await _mint(client, admin_headers)

    first = await client.post("/api/v1/devices/enroll", json=_device_payload(token, "test-device"))
    assert first.status_code == 201
    body = first.json()
    assert body["device_id"].startswith("dev_")
    assert len(body["device_secret"]) > 20

    replay = await client.post("/api/v1/devices/enroll", json=_device_payload(token, "replay"))
    assert replay.status_code == 409


async def test_invalid_token_rejected(client):
    response = await client.post(
        "/api/v1/devices/enroll", json=_device_payload("not-a-real-token", "bad")
    )
    assert response.status_code == 401


async def test_enrolled_device_is_listed(client, admin_headers):
    token = await _mint(client, admin_headers)
    enrolled = await client.post(
        "/api/v1/devices/enroll", json=_device_payload(token, "listed-device")
    )
    device_id = enrolled.json()["device_id"]

    listing = await client.get("/api/v1/devices", headers=admin_headers)
    assert listing.status_code == 200
    assert any(device["id"] == device_id for device in listing.json())
