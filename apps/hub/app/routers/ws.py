import logging
from datetime import datetime, timezone

from fastapi import APIRouter, WebSocket, WebSocketDisconnect

from app import events
from app.config import get_settings
from app.connections import manager
from app.db import get_sessionmaker
from app.models import Device
from app.security import verify_secret

logger = logging.getLogger(__name__)
router = APIRouter()

CLOSE_UNAUTHORIZED = 4401
CLOSE_REVOKED = 4403
CLOSE_PROTOCOL = 4400


async def _authenticate(payload: dict) -> Device | None:
    device_id = payload.get("device_id")
    secret = payload.get("secret")
    if not isinstance(device_id, str) or not isinstance(secret, str):
        return None
    async with get_sessionmaker()() as session:
        device = await session.get(Device, device_id)
        if device is None or not verify_secret(secret, device.secret_hash):
            return None
        return device


async def _mark(device_id: str, status: str, observed: dict | None = None) -> None:
    async with get_sessionmaker()() as session:
        device = await session.get(Device, device_id)
        if device is None or device.status == "revoked":
            return
        device.status = status
        now = datetime.now(timezone.utc)
        device.last_seen_at = now
        if observed is not None:
            device.observed_state = observed
            device.observed_at = now
        await events.emit(
            session, type=f"device.{status}", source="hub", device_id=device_id
        )
        await session.commit()


@router.websocket("/devices/connect")
async def device_connect(websocket: WebSocket) -> None:
    settings = get_settings()
    await websocket.accept()

    try:
        first = await websocket.receive_json()
    except (WebSocketDisconnect, ValueError):
        await websocket.close(code=CLOSE_PROTOCOL)
        return

    if first.get("type") != "hello":
        await websocket.send_json({"type": "hello.error", "reason": "expected hello"})
        await websocket.close(code=CLOSE_PROTOCOL)
        return

    device = await _authenticate(first)
    if device is None:
        await websocket.send_json({"type": "hello.error", "reason": "unauthorized"})
        await websocket.close(code=CLOSE_UNAUTHORIZED)
        return
    if device.status == "revoked":
        await websocket.send_json({"type": "hello.error", "reason": "revoked"})
        await websocket.close(code=CLOSE_REVOKED)
        return

    device_id = device.id
    previous = await manager.register(device_id, websocket)
    if previous is not None:
        await previous.close(code=CLOSE_PROTOCOL)

    await websocket.send_json(
        {
            "type": "hello.ok",
            "device_id": device_id,
            "heartbeat_interval_seconds": max(10, settings.heartbeat_timeout_seconds // 3),
            "desired_state": device.desired_state,
        }
    )
    await _mark(device_id, "online", first.get("observed_state"))
    logger.info("device connected", extra={"device_id": device_id})

    try:
        while True:
            message = await websocket.receive_json()
            kind = message.get("type")
            if kind == "heartbeat":
                await _mark(device_id, "online", message.get("observed_state"))
                await websocket.send_json({"type": "heartbeat.ack"})
            elif kind == "ping":
                await websocket.send_json({"type": "pong"})
            else:
                await websocket.send_json(
                    {"type": "error", "reason": f"unsupported message type: {kind}"}
                )
    except WebSocketDisconnect:
        pass
    except ValueError:
        await websocket.close(code=CLOSE_PROTOCOL)
    finally:
        await manager.unregister(device_id, websocket)
        await _mark(device_id, "offline")
        logger.info("device disconnected", extra={"device_id": device_id})
