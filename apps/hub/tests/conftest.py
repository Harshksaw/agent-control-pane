import os

import pytest
from httpx import ASGITransport, AsyncClient

os.environ.setdefault("ACP_ADMIN_TOKEN", "test-admin-token")

from app.config import get_settings
from app.db import dispose_engine
from app.main import create_app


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
