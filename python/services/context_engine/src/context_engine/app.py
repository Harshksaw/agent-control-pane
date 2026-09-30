"""HTTP application. Health endpoints only during bootstrap."""

import logging
from typing import Literal

from fastapi import FastAPI
from pydantic import BaseModel

from context_engine import __version__
from context_engine.settings import Settings

log = logging.getLogger(__name__)


class Health(BaseModel):
    status: Literal["ok"] = "ok"
    version: str = __version__


class Ready(BaseModel):
    status: Literal["ready", "not_ready"]
    checks: dict[str, str]


def create_app(settings: Settings | None = None) -> FastAPI:
    settings = settings or Settings()
    app = FastAPI(title="Remote Orchestrator Context Engine", version=__version__)

    @app.get("/health")
    def health() -> Health:
        """Liveness: the process is serving requests."""
        return Health()

    @app.get("/ready")
    def ready() -> Ready:
        """Readiness. No dependencies yet; model providers and the control
        plane will be checked here once the engine calls them."""
        return Ready(status="ready", checks={})

    log.info("context engine configured", extra={"env": settings.env})
    return app
