import logging
from contextlib import asynccontextmanager

from fastapi import FastAPI
from pythonjsonlogger import json as jsonlogger

from app.config import get_settings
from app.db import dispose_engine
from app.routers import devices, health, ws


def configure_logging(level: str) -> None:
    handler = logging.StreamHandler()
    handler.setFormatter(jsonlogger.JsonFormatter("%(asctime)s %(levelname)s %(name)s %(message)s"))
    root = logging.getLogger()
    root.handlers = [handler]
    root.setLevel(level)


@asynccontextmanager
async def lifespan(app: FastAPI):
    configure_logging(get_settings().log_level)
    yield
    await dispose_engine()


def create_app() -> FastAPI:
    settings = get_settings()
    app = FastAPI(
        title="Agentic Control Plane Hub",
        version=settings.version,
        lifespan=lifespan,
    )
    app.include_router(health.router, prefix=settings.api_prefix)
    app.include_router(devices.router, prefix=settings.api_prefix)
    app.include_router(ws.router, prefix=settings.api_prefix)
    return app


app = create_app()
