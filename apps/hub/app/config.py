from functools import lru_cache

from pydantic_settings import BaseSettings, SettingsConfigDict


class Settings(BaseSettings):
    model_config = SettingsConfigDict(env_prefix="ACP_", env_file=".env", extra="ignore")

    database_url: str = "postgresql+asyncpg://acp_app:change-me@localhost:5433/acp"
    log_level: str = "INFO"
    enrollment_token_ttl_minutes: int = 60
    heartbeat_timeout_seconds: int = 90
    api_prefix: str = "/api/v1"
    public_base_url: str = "http://localhost:8080"
    admin_token: str = ""
    version: str = "0.1.0"


@lru_cache
def get_settings() -> Settings:
    return Settings()
