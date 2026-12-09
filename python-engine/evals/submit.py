from __future__ import annotations

import json
from pathlib import Path
from typing import Any

from evals.assertions import Observation
from evals.firmware import Task
from evals.observe import observation_from_events

TERMINAL_EVENTS = frozenset({"done", "error", "cancelled"})


class HttpSubmit:

    def __init__(
        self,
        base_url: str,
        api_key: str,
        *,
        timeout: float = 300.0,
        session_prefix: str = "eval",
    ) -> None:
        self._base_url = base_url.rstrip("/")
        self._api_key = api_key
        self._timeout = timeout
        self._session_prefix = session_prefix

    async def __call__(self, task: Task, workspace: Path) -> Observation:
        session_id = f"{self._session_prefix}-{task.id}"
        events = await self.run_session(session_id, task.prompt)
        return observation_from_events(events)

    async def run_session(self, session_id: str, prompt: str) -> list[dict[str, Any]]:
        import httpx

        headers = {"X-API-Key": self._api_key} if self._api_key else {}
        events: list[dict[str, Any]] = []
        async with httpx.AsyncClient(
            base_url=self._base_url, timeout=self._timeout, headers=headers
        ) as client:
            await client.post("/submit", json={"session_id": session_id, "content": prompt})
            async with client.stream(
                "GET", "/events", params={"session_id": session_id}
            ) as resp:
                async for line in resp.aiter_lines():
                    event = _parse_sse_line(line)
                    if event is None:
                        continue
                    events.append(event)
                    if str(event.get("type", "")) in TERMINAL_EVENTS:
                        break
        return events


class ScriptedSubmit:

    def __init__(self, scripts: dict[str, dict[str, Any]]) -> None:
        self._scripts = scripts

    async def __call__(self, task: Task, workspace: Path) -> Observation:
        script = self._scripts.get(task.id) or {}
        for rel, content in (script.get("write_files") or {}).items():
            target = workspace / str(rel)
            target.parent.mkdir(parents=True, exist_ok=True)
            target.write_text(str(content), encoding="utf-8")
        return observation_from_events(list(script.get("events") or []))


def _parse_sse_line(line: str) -> dict[str, Any] | None:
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
