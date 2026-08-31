from fastapi import APIRouter, Depends
from sqlalchemy.ext.asyncio import AsyncSession

from app.config import get_settings
from app.db import get_session
from app.deps import require_admin
from app.models import Device
from app.schemas import (
    AuditChainResponse,
    DeviceEnrollRequest,
    DeviceEnrollResponse,
    DeviceResponse,
    EnrollmentTokenCreate,
    EnrollmentTokenResponse,
)
from app.services import audit
from app.services import devices as device_service
from app.services import enrollment

router = APIRouter(tags=["devices"])


@router.post("/enrollment-tokens", response_model=EnrollmentTokenResponse, status_code=201)
async def create_enrollment_token(
    body: EnrollmentTokenCreate,
    admin: str = Depends(require_admin),
    session: AsyncSession = Depends(get_session),
) -> EnrollmentTokenResponse:
    settings = get_settings()
    record, token = await enrollment.create_token(
        session, admin_id=admin, labels=body.labels, ttl_minutes=body.ttl_minutes
    )
    return EnrollmentTokenResponse(
        id=record.id,
        token=token,
        expires_at=record.expires_at,
        enroll_url=f"{settings.public_base_url}{settings.api_prefix}/devices/enroll",
    )


@router.post("/devices/enroll", response_model=DeviceEnrollResponse, status_code=201)
async def enroll_device(
    body: DeviceEnrollRequest,
    session: AsyncSession = Depends(get_session),
) -> DeviceEnrollResponse:
    device, secret = await enrollment.enroll(session, **body.model_dump())
    return DeviceEnrollResponse(
        device_id=device.id,
        device_secret=secret,
        heartbeat_interval_seconds=device_service.heartbeat_interval_seconds(),
    )


@router.get("/devices", response_model=list[DeviceResponse])
async def list_devices(
    admin: str = Depends(require_admin),
    session: AsyncSession = Depends(get_session),
) -> list[Device]:
    return await device_service.list_all(session)


@router.post("/devices/{device_id}/revoke", response_model=DeviceResponse)
async def revoke_device(
    device_id: str,
    admin: str = Depends(require_admin),
    session: AsyncSession = Depends(get_session),
) -> Device:
    return await device_service.revoke(session, admin_id=admin, device_id=device_id)


@router.get("/audit/verify", response_model=AuditChainResponse)
async def verify_audit_chain(
    admin: str = Depends(require_admin),
    session: AsyncSession = Depends(get_session),
) -> AuditChainResponse:
    valid, broken_at = await audit.verify_chain(session)
    return AuditChainResponse(valid=valid, broken_at_seq=broken_at)
