from sqlalchemy.ext.asyncio import AsyncSession

from app.ids import new_id
from app.models import Event


async def emit(
    session: AsyncSession,
    *,
    type: str,
    source: str,
    device_id: str | None = None,
    payload: dict | None = None,
) -> Event:
    event = Event(
        id=new_id("event"),
        type=type,
        source=source,
        device_id=device_id,
        payload=payload or {},
    )
    session.add(event)
    return event
