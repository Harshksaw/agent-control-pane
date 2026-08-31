class ServiceError(Exception):
    """A domain-level failure.

    Services raise these; routers translate them to HTTP. Nothing under
    services/ imports fastapi, so the domain layer stays callable from the
    WebSocket handler, the reaper, and tests without an HTTP request.
    """

    status_code = 400

    def __init__(self, detail: str) -> None:
        self.detail = detail
        super().__init__(detail)


class Unauthorized(ServiceError):
    status_code = 401


class NotFound(ServiceError):
    status_code = 404


class Conflict(ServiceError):
    status_code = 409


class Gone(ServiceError):
    status_code = 410
