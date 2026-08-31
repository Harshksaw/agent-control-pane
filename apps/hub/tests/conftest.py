"""Test fixtures.

Every run gets its own PostgreSQL database, created from the same migrations
production uses, and dropped afterwards. Nothing here touches the development
database.
"""

import asyncio
import os
import uuid
from pathlib import Path

import pytest
from httpx import ASGITransport, AsyncClient
from sqlalchemy import text
from sqlalchemy.ext.asyncio import create_async_engine

os.environ.setdefault("ACP_ADMIN_TOKEN", "test-admin-token")

from app.config import get_settings
from app.db import dispose_engine
from app.deps import SYSTEM_PRINCIPAL_ID
from app.main import create_app

HUB_ROOT = Path(__file__).resolve().parent.parent

# Truncated between tests. Child tables first; CASCADE covers the rest.
TABLES = (
    "idempotency_keys",
    "audit_events",
    "events",
    "devices",
    "enrollment_tokens",
    "principals",
)


def _swap_database(url: str, name: str) -> str:
    return f"{url.rpartition('/')[0]}/{name}"


async def _run_on(url: str, *statements: str) -> None:
    engine = create_async_engine(url, isolation_level="AUTOCOMMIT")
    async with engine.connect() as conn:
        for statement in statements:
            await conn.execute(text(statement))
    await engine.dispose()


def _migrate(owner_url: str) -> None:
    from alembic import command
    from alembic.config import Config

    config = Config(str(HUB_ROOT / "alembic.ini"))
    config.set_main_option("script_location", str(HUB_ROOT / "migrations"))
    previous = os.environ.get("ACP_MIGRATION_DATABASE_URL")
    os.environ["ACP_MIGRATION_DATABASE_URL"] = owner_url
    try:
        command.upgrade(config, "head")
    finally:
        if previous is not None:
            os.environ["ACP_MIGRATION_DATABASE_URL"] = previous


@pytest.fixture(scope="session", autouse=True)
def test_database():
    """Create a throwaway database for this run and point the app at it.

    Migrations are what create the schema *and* the acp_app grants, so the
    test database enforces the same privilege separation as production.
    """
    admin_url = os.environ["ACP_MIGRATION_DATABASE_URL"]
    app_url = os.environ["ACP_DATABASE_URL"]
    name = f"acp_test_{uuid.uuid4().hex[:8]}"

    asyncio.run(
        _run_on(
            admin_url,
            f'DROP DATABASE IF EXISTS "{name}" WITH (FORCE)',
            f'CREATE DATABASE "{name}"',
        )
    )

    owner_url = _swap_database(admin_url, name)
    _migrate(owner_url)

    os.environ["ACP_DATABASE_URL"] = _swap_database(app_url, name)
    os.environ["ACP_MIGRATION_DATABASE_URL"] = owner_url
    get_settings.cache_clear()

    yield owner_url

    asyncio.run(dispose_engine())
    os.environ["ACP_MIGRATION_DATABASE_URL"] = admin_url
    os.environ["ACP_DATABASE_URL"] = app_url
    get_settings.cache_clear()
    asyncio.run(_run_on(admin_url, f'DROP DATABASE IF EXISTS "{name}" WITH (FORCE)'))


@pytest.fixture(autouse=True)
async def clean_tables(test_database):
    """Reset state before each test, as the owner role.

    RESTART IDENTITY resets audit_events.seq so chain assertions are
    deterministic. The system principal is re-seeded because the migration
    inserts it and enrollment tokens reference it.
    """
    engine = create_async_engine(test_database, isolation_level="AUTOCOMMIT")
    async with engine.connect() as conn:
        await conn.execute(
            text(f"TRUNCATE {', '.join(TABLES)} RESTART IDENTITY CASCADE")
        )
        await conn.execute(
            text(
                "INSERT INTO principals (id, kind, name) "
                "VALUES (:id, 'system', 'system admin')"
            ),
            {"id": SYSTEM_PRINCIPAL_ID},
        )
    await engine.dispose()
    yield


@pytest.fixture
def admin_headers() -> dict:
    return {"Authorization": f"Bearer {get_settings().admin_token}"}


@pytest.fixture
async def client() -> AsyncClient:
    app = create_app()
    transport = ASGITransport(app=app)
    async with AsyncClient(transport=transport, base_url="http://test") as instance:
        yield instance
    await dispose_engine()
