from __future__ import annotations

import logging
from typing import Any, cast

import httpx

logger = logging.getLogger(__name__)


class SystemToolClient:

    def __init__(
        self,
        go_url: str,
        internal_token: str,
        timeout: int = 30,
        max_retries: int = 3,
    ):
        self._go_url = go_url.rstrip("/")
        self._token = internal_token
        self._timeout = timeout
        self._max_retries = max_retries
        self._http: httpx.AsyncClient | None = None

    async def _get_client(self) -> httpx.AsyncClient:
        if self._http is None:
            self._http = httpx.AsyncClient(
                timeout=self._timeout,
                headers={"X-Internal-Token": self._token},
            )
        return self._http

    async def execute(
        self,
        tool_name: str,
        params: dict[str, Any],
        tenant_id: int,
        user_id: str,
    ) -> dict[str, Any]:
        client = await self._get_client()

        for attempt in range(self._max_retries):
            try:
                resp = await client.post(
                    f"{self._go_url}/v1/tools/execute",
                    json={
                        "name": tool_name,
                        "input": params,
                        "tenant_id": tenant_id,
                        "user_id": user_id,
                    },
                )

                if resp.status_code == 402:
                    return {"error": "insufficient_balance", "message": resp.text}

                if resp.status_code == 401:
                    return {
                        "error": "unauthorized",
                        "message": "Internal token invalid",
                    }

                resp.raise_for_status()
                return cast("dict[str, Any]", resp.json())

            except httpx.TimeoutException:
                logger.warning(
                    "Tool execution timeout (attempt %d/%d): %s",
                    attempt + 1,
                    self._max_retries,
                    tool_name,
                )
                if attempt == self._max_retries - 1:
                    return {
                        "error": "timeout",
                        "message": f"Tool '{tool_name}' execution timeout",
                    }

            except httpx.HTTPStatusError as e:
                logger.error("Tool execution HTTP error: %s", e)
                if attempt == self._max_retries - 1:
                    return {"error": "http_error", "message": str(e)}

            except Exception as e:
                logger.error("Tool execution error: %s", e)
                if attempt == self._max_retries - 1:
                    return {"error": "execution_error", "message": str(e)}

        return {
            "error": "max_retries_exceeded",
            "message": f"Tool '{tool_name}' failed after {self._max_retries} attempts",
        }

    async def close(self) -> None:
        if self._http:
            await self._http.aclose()
            self._http = None
