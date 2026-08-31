import hashlib
import json

from sqlalchemy import select, text
from sqlalchemy.ext.asyncio import AsyncSession

from app.ids import new_id
from app.models import AuditEvent

GENESIS_HASH = "0" * 64

# Stable key for pg_advisory_xact_lock. Derived from a string so it is
# self-documenting and will not collide with locks added later.
CHAIN_LOCK_KEY = int.from_bytes(
    hashlib.sha256(b"acp:audit_chain").digest()[:8], "big", signed=True
)


def _digest(prev_hash: str, core: dict) -> str:
    canonical = json.dumps(core, sort_keys=True, separators=(",", ":"), default=str)
    return hashlib.sha256(f"{prev_hash}{canonical}".encode("utf-8")).hexdigest()


async def acquire_chain_lock(session: AsyncSession) -> None:
    """Serialise chain appends across every hub process.

    Held until the caller commits or rolls back, so reading the tip and
    inserting the new row cannot interleave with another transaction.
    Named so tests can disable it and observe the chain fork.
    """
    await session.execute(
        text("SELECT pg_advisory_xact_lock(:key)"), {"key": CHAIN_LOCK_KEY}
    )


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
    await acquire_chain_lock(session)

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
