"""Entry point: ``uv run context-engine`` or ``python -m context_engine``."""

import uvicorn

from context_core.logging import configure
from context_engine.app import create_app
from context_engine.settings import Settings


def main() -> None:
    settings = Settings()
    configure("context-engine", settings.log_level, settings.log_format)
    uvicorn.run(
        create_app(settings),
        host=settings.host,
        port=settings.port,
        log_config=None,  # keep our JSON logging; uvicorn logs through the root logger
        access_log=False,
    )


if __name__ == "__main__":
    main()
