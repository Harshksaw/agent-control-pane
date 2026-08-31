import logging

from fastapi import APIRouter, WebSocket, WebSocketDisconnect

from app.connections import manager
from app.db import get_sessionmaker
from app.services import devices as device_service

logger = logging.getLogger(__name__)
router = APIRouter()

CLOSE_UNAUTHORIZED = 4401
CLOSE_REVOKED = 4403
CLOSE_PROTOCOL = 4400


@router.websocket("/devices/connect")
async def device_connect(websocket: WebSocket) -> None:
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

    async with get_sessionmaker()() as session:
        device = await device_service.authenticate(
            session, device_id=first.get("device_id"), secret=first.get("secret")
        )
        if device is None:
            await websocket.send_json({"type": "hello.error", "reason": "unauthorized"})
            await websocket.close(code=CLOSE_UNAUTHORIZED)
            return
        if device.status == "revoked":
            await websocket.send_json({"type": "hello.error", "reason": "revoked"})
            await websocket.close(code=CLOSE_REVOKED)
            return
        device_id = device.id
        desired_state = device.desired_state

    previous = await manager.register(device_id, websocket)
    if previous is not None:
        await previous.close(code=CLOSE_PROTOCOL)

    await websocket.send_json(
        {
            "type": "hello.ok",
            "device_id": device_id,
            "heartbeat_interval_seconds": device_service.heartbeat_interval_seconds(),
            "desired_state": desired_state,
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


async def _mark(device_id: str, status: str, observed: dict | None = None) -> None:
    async with get_sessionmaker()() as session:
        await device_service.mark_status(
            session, device_id=device_id, status=status, observed=observed
        )
