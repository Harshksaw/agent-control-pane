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


async def test_concurrent_appends_keep_the_chain_valid(client, admin_headers):
    """Two transactions appending at once must not read the same chain tip.

    Without pg_advisory_xact_lock in audit.acquire_chain_lock this forks the
    chain: several rows share a prev_hash and verify_chain reports a break.
    """
    import asyncio

    from app.services import audit

    async def append(index: int) -> None:
        async with get_sessionmaker()() as session:
            await audit.record(
                session,
                actor_type="system",
                actor_id="test",
                action="concurrency.probe",
                target=f"probe-{index}",
            )
            await session.commit()

    await asyncio.gather(*(append(i) for i in range(8)))

    response = await client.get("/api/v1/audit/verify", headers=admin_headers)
    assert response.json() == {"valid": True, "broken_at_seq": None}


async def test_chain_forks_without_the_lock(client, admin_headers, monkeypatch):
    """The negative case: proves the lock is what keeps the chain intact.

    Deliberately corrupts the chain, which is only safe because each test
    gets its own database.
    """
    import asyncio

    from app.services import audit

    async def no_lock(session) -> None:
        return None

    monkeypatch.setattr(audit, "acquire_chain_lock", no_lock)

    async def append(index: int) -> None:
        async with get_sessionmaker()() as session:
            await audit.record(
                session,
                actor_type="system",
                actor_id="test",
                action="concurrency.probe",
                target=f"probe-{index}",
            )
            await session.commit()

    await asyncio.gather(*(append(i) for i in range(8)))

    response = await client.get("/api/v1/audit/verify", headers=admin_headers)
    assert response.json()["valid"] is False
