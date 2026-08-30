from fastapi import Header, HTTPException, status

from app.config import get_settings

SYSTEM_PRINCIPAL_ID = "prn_system_admin"


async def require_admin(authorization: str = Header(default="")) -> str:
    settings = get_settings()
    if not settings.admin_token:
        raise HTTPException(
            status_code=status.HTTP_503_SERVICE_UNAVAILABLE,
            detail="ACP_ADMIN_TOKEN is not configured",
        )
    scheme, _, token = authorization.partition(" ")
    if scheme.lower() != "bearer" or token != settings.admin_token:
        raise HTTPException(status_code=status.HTTP_401_UNAUTHORIZED, detail="unauthorized")
    return SYSTEM_PRINCIPAL_ID
