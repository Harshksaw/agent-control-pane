from datetime import datetime, timedelta, timezone

from fastapi import APIRouter, Depends, HTTPException, status
from sqlalchemy import select
from sqlalchemy.ext.asyncio import AsyncSession

from app import audit, events
from app.config import get_settings
from app.db import get_session
from app.deps import require_admin
from app.ids import new_id
from app.models import Device, EnrollmentToken, Principal
from app.schemas import (
    AuditChainResponse,
    DeviceEnrollRequest,
    DeviceEnrollResponse,
    DeviceResponse,
    EnrollmentTokenCreate,
    EnrollmentTokenResponse,
)
from app.security import generate_secret, hash_secret

router = APIRouter(tags=["devices"])


@router.post("/enrollment-tokens", response_model=EnrollmentTokenResponse, status_code=201)
async def create_enrollment_token(
    body: EnrollmentTokenCreate,
    admin: str = Depends(require_admin),
    session: AsyncSession = Depends(get_session),
) -> EnrollmentTokenResponse:
    settings = get_settings()
    ttl = body.ttl_minutes or settings.enrollment_token_ttl_minutes
    token = generate_secret()
    record = EnrollmentToken(
        id=new_id("enrollment_token"),
        token_hash=hash_secret(token),
        created_by=admin,
        labels=body.labels,
        expires_at=datetime.now(timezone.utc) + timedelta(minutes=ttl),
    )
    session.add(record)
    await audit.record(
        session,
        actor_type="user",
        actor_id=admin,
        action="enrollment_token.created",
        target=record.id,
        payload={"labels": body.labels, "ttl_minutes": ttl},
    )
    await session.commit()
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
    settings = get_settings()
    result = await session.execute(
        select(EnrollmentToken)
        .where(EnrollmentToken.token_hash == hash_secret(body.enrollment_token))
        .with_for_update()
    )
    token = result.scalar_one_or_none()
    if token is None:
        raise HTTPException(status_code=status.HTTP_401_UNAUTHORIZED, detail="invalid token")
    if token.used_at is not None:
        raise HTTPException(status_code=status.HTTP_409_CONFLICT, detail="token already used")
    if token.expires_at <= datetime.now(timezone.utc):
        raise HTTPException(status_code=status.HTTP_410_GONE, detail="token expired")

    principal = Principal(id=new_id("principal"), kind="device", name=body.name)
    session.add(principal)
    await session.flush()

    secret = generate_secret()
    device = Device(
        id=new_id("device"),
        principal_id=principal.id,
        name=body.name,
        hostname=body.hostname,
        os=body.os,
        arch=body.arch,
        agent_version=body.agent_version,
        secret_hash=hash_secret(secret),
        status="enrolled",
        labels=token.labels,
    )
    session.add(device)

    token.used_at = datetime.now(timezone.utc)
    token.used_by_device_id = device.id

    await events.emit(
        session,
        type="device.enrolled",
        source="hub",
        device_id=device.id,
        payload={"hostname": body.hostname, "arch": body.arch},
    )
    await audit.record(
        session,
        actor_type="device",
        actor_id=device.id,
        action="device.enrolled",
        target=device.id,
        reason="enrollment token redeemed",
        payload={"token_id": token.id, "hostname": body.hostname},
    )
    await session.commit()
    return DeviceEnrollResponse(
        device_id=device.id,
        device_secret=secret,
        heartbeat_interval_seconds=max(10, settings.heartbeat_timeout_seconds // 3),
    )


@router.get("/devices", response_model=list[DeviceResponse])
async def list_devices(
    admin: str = Depends(require_admin),
    session: AsyncSession = Depends(get_session),
) -> list[Device]:
    result = await session.execute(select(Device).order_by(Device.created_at.desc()))
    return list(result.scalars())


@router.post("/devices/{device_id}/revoke", response_model=DeviceResponse)
async def revoke_device(
    device_id: str,
    admin: str = Depends(require_admin),
    session: AsyncSession = Depends(get_session),
) -> Device:
    device = await session.get(Device, device_id)
    if device is None:
        raise HTTPException(status_code=status.HTTP_404_NOT_FOUND, detail="device not found")
    device.status = "revoked"
    await audit.record(
        session,
        actor_type="user",
        actor_id=admin,
        action="device.revoked",
        target=device.id,
    )
    await session.commit()
    return device


@router.get("/audit/verify", response_model=AuditChainResponse)
async def verify_audit_chain(
    admin: str = Depends(require_admin),
    session: AsyncSession = Depends(get_session),
) -> AuditChainResponse:
    valid, broken_at = await audit.verify_chain(session)
    return AuditChainResponse(valid=valid, broken_at_seq=broken_at)
