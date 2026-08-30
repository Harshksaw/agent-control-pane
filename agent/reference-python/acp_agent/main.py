import argparse
import asyncio
import json
import logging
import os
import sys
from urllib.parse import urlparse

import httpx
import websockets

from acp_agent import facts, identity

logger = logging.getLogger("acp-agent")

DEFAULT_HEARTBEAT_SECONDS = 30
RECONNECT_MIN_SECONDS = 2
RECONNECT_MAX_SECONDS = 60


def ws_url(hub_url: str) -> str:
    parsed = urlparse(hub_url)
    scheme = "wss" if parsed.scheme == "https" else "ws"
    return f"{scheme}://{parsed.netloc}/api/v1/devices/connect"


async def enroll(hub_url: str, token: str, name: str) -> dict:
    payload = {"enrollment_token": token, "name": name, **facts.static_facts()}
    async with httpx.AsyncClient(timeout=20.0) as client:
        response = await client.post(f"{hub_url}/api/v1/devices/enroll", json=payload)
    if response.status_code != 201:
        raise RuntimeError(f"enrollment failed [{response.status_code}]: {response.text}")
    body = response.json()
    record = {
        "hub_url": hub_url,
        "device_id": body["device_id"],
        "device_secret": body["device_secret"],
        "heartbeat_interval_seconds": body.get(
            "heartbeat_interval_seconds", DEFAULT_HEARTBEAT_SECONDS
        ),
    }
    path = identity.save(record)
    logger.info("enrolled as %s (identity at %s)", record["device_id"], path)
    return record


async def _session(record: dict) -> None:
    url = ws_url(record["hub_url"])
    async with websockets.connect(url, ping_interval=20, ping_timeout=20) as socket:
        await socket.send(
            json.dumps(
                {
                    "type": "hello",
                    "device_id": record["device_id"],
                    "secret": record["device_secret"],
                    "observed_state": facts.observed_state(),
                }
            )
        )
        greeting = json.loads(await socket.recv())
        if greeting.get("type") != "hello.ok":
            raise RuntimeError(f"hub rejected connection: {greeting}")

        interval = greeting.get("heartbeat_interval_seconds", DEFAULT_HEARTBEAT_SECONDS)
        logger.info("connected to hub, heartbeat every %ss", interval)

        async def heartbeat() -> None:
            while True:
                await asyncio.sleep(interval)
                await socket.send(
                    json.dumps(
                        {"type": "heartbeat", "observed_state": facts.observed_state()}
                    )
                )

        async def receive() -> None:
            async for raw in socket:
                message = json.loads(raw)
                if message.get("type") not in {"heartbeat.ack", "pong"}:
                    logger.info("hub message: %s", message)

        beat = asyncio.create_task(heartbeat())
        listen = asyncio.create_task(receive())
        done, pending = await asyncio.wait(
            {beat, listen}, return_when=asyncio.FIRST_COMPLETED
        )
        for task in pending:
            task.cancel()
        for task in done:
            task.result()


async def run(record: dict) -> None:
    delay = RECONNECT_MIN_SECONDS
    while True:
        try:
            await _session(record)
            delay = RECONNECT_MIN_SECONDS
        except Exception as error:
            logger.warning("connection lost (%s), retrying in %ss", error, delay)
            await asyncio.sleep(delay)
            delay = min(delay * 2, RECONNECT_MAX_SECONDS)


def cli() -> None:
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(message)s")
    parser = argparse.ArgumentParser(prog="acp-agent")
    sub = parser.add_subparsers(dest="command", required=True)

    enroll_parser = sub.add_parser("enroll")
    enroll_parser.add_argument("--hub-url", default=os.environ.get("ACP_HUB_URL"))
    enroll_parser.add_argument("--token", default=os.environ.get("ACP_ENROLLMENT_TOKEN"))
    enroll_parser.add_argument("--name", default=facts.static_facts()["hostname"])

    sub.add_parser("run")
    sub.add_parser("status")

    args = parser.parse_args()

    if args.command == "enroll":
        if not args.hub_url or not args.token:
            parser.error("--hub-url and --token are required")
        record = asyncio.run(enroll(args.hub_url, args.token, args.name))
        asyncio.run(run(record))
        return

    record = identity.load()
    if record is None:
        print("no identity found, run: acp-agent enroll --hub-url ... --token ...", file=sys.stderr)
        raise SystemExit(1)

    if args.command == "status":
        print(json.dumps({"device_id": record["device_id"], "hub_url": record["hub_url"]}, indent=2))
        return

    asyncio.run(run(record))


if __name__ == "__main__":
    cli()
