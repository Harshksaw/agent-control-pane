from pydantic import Field

from context_core.settings import CommonSettings


class Settings(CommonSettings):
    host: str = Field(default="127.0.0.1", validation_alias="RO_CONTEXT_ENGINE_HOST")
    port: int = Field(default=8090, validation_alias="RO_CONTEXT_ENGINE_PORT")
    # Where results will be submitted. Not called yet.
    control_plane_url: str = Field(
        default="http://127.0.0.1:8080", validation_alias="RO_CONTROL_PLANE_URL"
    )
