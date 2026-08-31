from datetime import datetime, timedelta, timezone

from sqlalchemy import select
from sqlalchemy.ext.asyncio import AsyncSession

from app.config import get_settings
from app.ids import new_id
from app.models import Device, EnrollmentToken, Principal
from app.security import generate_secret, hash_secret
from app.services import audit, events
from app.services.errors import Conflict, Gone, Unauthorized


async def create_token(
    session: AsyncSession,
    *,
    admin_id: str,
    labels: dict,
    ttl_minutes: int | None = None,
) -> tuple[EnrollmentToken, str]:
    """Mint a single-use enrollment token.

    Returns the record and the plaintext token. The plaintext exists only
    here and in the response; only its hash is stored.
    """
    ttl = ttl_minutes or get_settings().enrollment_token_ttl_minutes
    token = generate_secret()
    record = EnrollmentToken(
        id=new_id("enrollment_token"),
        token_hash=hash_secret(token),
        created_by=admin_id,
        labels=labels,
        expires_at=datetime.now(timezone.utc) + timedelta(minutes=ttl),
    )
    session.add(record)
    await audit.record(
        session,
        actor_type="user",
        actor_id=admin_id,
        action="enrollment_token.created",
        target=record.id,
        payload={"labels": labels, "ttl_minutes": ttl},
    )
    await session.commit()
    return record, token


async def enroll(
    session: AsyncSession,
    *,
    enrollment_token: str,
    name: str,
    hostname: str,
    os: str,
    arch: str,
    agent_version: str,
) -> tuple[Device, str]:
    """Redeem a token and create a device. Returns the device and its secret."""
    result = await session.execute(
        select(EnrollmentToken)
        .where(EnrollmentToken.token_hash == hash_secret(enrollment_token))
        .with_for_update()
    )
    token = result.scalar_one_or_none()
    if token is None:
        raise Unauthorized("invalid token")
    if token.used_at is not None:
        raise Conflict("token already used")
    if token.expires_at <= datetime.now(timezone.utc):
        raise Gone("token expired")

    principal = Principal(id=new_id("principal"), kind="device", name=name)
    session.add(principal)
    await session.flush()

    secret = generate_secret()
    device = Device(
        id=new_id("device"),
        principal_id=principal.id,
        name=name,
        hostname=hostname,
        os=os,
        arch=arch,
        agent_version=agent_version,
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
        payload={"hostname": hostname, "arch": arch},
    )
    await audit.record(
        session,
        actor_type="device",
        actor_id=device.id,
        action="device.enrolled",
        target=device.id,
        reason="enrollment token redeemed",
        payload={"token_id": token.id, "hostname": hostname},
    )
    await session.commit()
    return device, secret
