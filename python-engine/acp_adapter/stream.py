from __future__ import annotations

import json
import logging
from collections.abc import AsyncIterator
from typing import Any

logger = logging.getLogger(__name__)

TERMINAL_EVENTS = frozenset({"done", "error", "cancelled"})

DEFAULT_TIMEOUT = 300.0


def parse_sse_line(line: str) -> dict[str, Any] | None:
    if not line.startswith("data:"):
        return None
    payload = line[len("data:") :].strip()
    if not payload:
        return None
    try:
        parsed = json.loads(payload)
    except ValueError:
        return None
    return parsed if isinstance(parsed, dict) else None


class ChironClient:

    def __init__(
        self,
        base_url: str,
        api_key: str,
        *,
        timeout: float = DEFAULT_TIMEOUT,
        transport: Any = None,
    ) -> None:
        self._base_url = base_url.rstrip("/")
        self._api_key = api_key
        self._timeout = timeout
        self._transport = transport

    def _headers(self) -> dict[str, str]:
        return {"X-API-Key": self._api_key} if self._api_key else {}

    def _httpx(self) -> Any:
        import httpx

        return httpx

    async def submit(self, session_id: str, content: str) -> None:
        httpx = self._httpx()
        async with httpx.AsyncClient(
            base_url=self._base_url,
            timeout=self._timeout,
            headers=self._headers(),
            transport=self._transport,
        ) as client:
            resp = await client.post(
                "/submit", json={"session_id": session_id, "content": content}
            )
            resp.raise_for_status()

    async def events(self, session_id: str) -> AsyncIterator[dict[str, Any]]:
        httpx = self._httpx()
        async with httpx.AsyncClient(
            base_url=self._base_url,
            timeout=self._timeout,
            headers=self._headers(),
            transport=self._transport,
        ) as client:
            async with client.stream(
                "GET", "/events", params={"session_id": session_id}
            ) as resp:
                resp.raise_for_status()
                async for line in resp.aiter_lines():
                    event = parse_sse_line(line)
                    if event is None:
                        continue
                    yield event
                    if str(event.get("type", "")) in TERMINAL_EVENTS:
                        return

    async def interrupt(self, session_id: str) -> bool:
        httpx = self._httpx()
        async with httpx.AsyncClient(
            base_url=self._base_url,
            timeout=self._timeout,
            headers=self._headers(),
            transport=self._transport,
        ) as client:
            resp = await client.post("/v1/agent/interrupt", json={"session_id": session_id})
            if resp.status_code != 200:
                logger.warning(
                    "interrupt rejected: status=%s body=%s", resp.status_code, resp.text[:200]
                )
                return False
            try:
                payload = resp.json()
            except ValueError:
                return False
            data = payload.get("data") if isinstance(payload, dict) else None
            return bool((data or payload).get("ok")) if isinstance(payload, dict) else False


async def stream_run(
    client: ChironClient, session_id: str, content: str
) -> AsyncIterator[dict[str, Any]]:
    try:
        await client.submit(session_id, content)
    except Exception as exc:  # noqa: BLE001
        logger.warning("submit failed: %s", exc)
        yield {"type": "error", "error": f"submit_failed: {exc}"}
        return

    try:
        async for event in client.events(session_id):
            yield event
    except Exception as exc:  # noqa: BLE001
        logger.warning("event stream failed: %s", exc)
        yield {"type": "error", "error": f"stream_failed: {exc}"}


async def interrupt(client: ChironClient, session_id: str) -> bool:
    try:
        return await client.interrupt(session_id)
    except Exception as exc:  # noqa: BLE001
        logger.warning("interrupt failed: %s", exc)
        return False
