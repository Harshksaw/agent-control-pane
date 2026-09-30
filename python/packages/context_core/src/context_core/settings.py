"""Environment-based configuration shared by every Python service."""

from typing import Literal

from pydantic import Field
from pydantic_settings import BaseSettings, SettingsConfigDict


class CommonSettings(BaseSettings):
    """Settings every service reads. Services subclass this and add their own."""

    model_config = SettingsConfigDict(extra="ignore", frozen=True)

    env: str = Field(default="development", validation_alias="RO_ENV")
    log_level: Literal["debug", "info", "warning", "error"] = Field(
        default="info", validation_alias="RO_LOG_LEVEL"
    )
    log_format: Literal["json", "text"] = Field(default="json", validation_alias="RO_LOG_FORMAT")
