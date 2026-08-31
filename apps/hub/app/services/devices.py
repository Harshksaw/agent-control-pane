from datetime import datetime, timezone

from sqlalchemy import select
from sqlalchemy.ext.asyncio import AsyncSession

from app.config import get_settings
from app.models import Device
from app.security import verify_secret
from app.services import audit, events
from app.services.errors import NotFound


def heartbeat_interval_seconds() -> int:
    """How often a device should report in. Derived, not configured directly,
    so the timeout and the interval cannot drift apart."""
    return max(10, get_settings().heartbeat_timeout_seconds // 3)


async def list_all(session: AsyncSession) -> list[Device]:
    result = await session.execute(select(Device).order_by(Device.created_at.desc()))
    return list(result.scalars())


async def revoke(session: AsyncSession, *, admin_id: str, device_id: str) -> Device:
    device = await session.get(Device, device_id)
    if device is None:
        raise NotFound("device not found")
    device.status = "revoked"
    await audit.record(
        session,
        actor_type="user",
        actor_id=admin_id,
        action="device.revoked",
        target=device.id,
    )
    await session.commit()
    return device


async def authenticate(
    session: AsyncSession, *, device_id: object, secret: object
) -> Device | None:
    if not isinstance(device_id, str) or not isinstance(secret, str):
        return None
    device = await session.get(Device, device_id)
    if device is None or not verify_secret(secret, device.secret_hash):
        return None
    return device


async def mark_status(
    session: AsyncSession,
    *,
    device_id: str,
    status: str,
    observed: dict | None = None,
) -> None:
    device = await session.get(Device, device_id)
    if device is None or device.status == "revoked":
        return
    device.status = status
    now = datetime.now(timezone.utc)
    device.last_seen_at = now
    if observed is not None:
        device.observed_state = observed
        device.observed_at = now
    await events.emit(session, type=f"device.{status}", source="hub", device_id=device_id)
    await session.commit()
