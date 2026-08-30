import asyncio

from fastapi import WebSocket


class ConnectionManager:
    def __init__(self) -> None:
        self._connections: dict[str, WebSocket] = {}
        self._lock = asyncio.Lock()

    async def register(self, device_id: str, websocket: WebSocket) -> WebSocket | None:
        async with self._lock:
            previous = self._connections.get(device_id)
            self._connections[device_id] = websocket
            return previous

    async def unregister(self, device_id: str, websocket: WebSocket) -> None:
        async with self._lock:
            if self._connections.get(device_id) is websocket:
                del self._connections[device_id]

    async def send(self, device_id: str, message: dict) -> bool:
        websocket = self._connections.get(device_id)
        if websocket is None:
            return False
        await websocket.send_json(message)
        return True

    def online_device_ids(self) -> list[str]:
        return list(self._connections)


manager = ConnectionManager()
