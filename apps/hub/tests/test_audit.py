from sqlalchemy import text

from app.db import get_sessionmaker


async def test_audit_chain_is_valid(client, admin_headers):
    await client.post("/api/v1/enrollment-tokens", json={}, headers=admin_headers)
    response = await client.get("/api/v1/audit/verify", headers=admin_headers)
    assert response.status_code == 200
    assert response.json() == {"valid": True, "broken_at_seq": None}


async def test_app_role_cannot_delete_audit_rows(client, admin_headers):
    await client.post("/api/v1/enrollment-tokens", json={}, headers=admin_headers)
    async with get_sessionmaker()() as session:
        try:
            await session.execute(text("DELETE FROM audit_events"))
            await session.commit()
        except Exception:
            return
    raise AssertionError("audit_events rows were deletable by the application role")
