import hashlib
import json

from sqlalchemy import select
from sqlalchemy.ext.asyncio import AsyncSession

from app.ids import new_id
from app.models import AuditEvent

GENESIS_HASH = "0" * 64


def _digest(prev_hash: str, core: dict) -> str:
    canonical = json.dumps(core, sort_keys=True, separators=(",", ":"), default=str)
    return hashlib.sha256(f"{prev_hash}{canonical}".encode("utf-8")).hexdigest()


async def record(
    session: AsyncSession,
    *,
    actor_type: str,
    actor_id: str,
    action: str,
    target: str,
    reason: str | None = None,
    payload: dict | None = None,
) -> AuditEvent:
    result = await session.execute(
        select(AuditEvent.hash).order_by(AuditEvent.seq.desc()).limit(1)
    )
    prev_hash = result.scalar_one_or_none() or GENESIS_HASH

    event_id = new_id("audit")
    core = {
        "id": event_id,
        "actor_type": actor_type,
        "actor_id": actor_id,
        "action": action,
        "target": target,
        "reason": reason,
        "payload": payload or {},
    }
    event = AuditEvent(
        id=event_id,
        actor_type=actor_type,
        actor_id=actor_id,
        action=action,
        target=target,
        reason=reason,
        payload=payload or {},
        prev_hash=prev_hash,
        hash=_digest(prev_hash, core),
    )
    session.add(event)
    return event


async def verify_chain(session: AsyncSession) -> tuple[bool, int | None]:
    result = await session.execute(select(AuditEvent).order_by(AuditEvent.seq.asc()))
    prev_hash = GENESIS_HASH
    for event in result.scalars():
        core = {
            "id": event.id,
            "actor_type": event.actor_type,
            "actor_id": event.actor_id,
            "action": event.action,
            "target": event.target,
            "reason": event.reason,
            "payload": event.payload,
        }
        if event.prev_hash != prev_hash or event.hash != _digest(prev_hash, core):
            return False, event.seq
        prev_hash = event.hash
    return True, None
