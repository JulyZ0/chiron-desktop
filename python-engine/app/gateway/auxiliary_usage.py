from __future__ import annotations

import logging
from typing import Any

logger = logging.getLogger(__name__)


def _int(value: Any) -> int:
    try:
        return max(int(value or 0), 0)
    except (TypeError, ValueError):
        return 0


def _runtime_tenant_id() -> int:
    try:
        from app.tools.context import get_tenant_id_int

        return int(get_tenant_id_int() or 0)
    except Exception:  # noqa: BLE001 — 取不到就是 0（不归属任何租户）
        return 0


def _runtime_user_id() -> str:
    try:
        from app.tools.context import get_user_id

        return str(get_user_id() or "")
    except Exception:  # noqa: BLE001
        return ""


def _resolve_budget(gateway: Any, budget: Any) -> Any:
    if budget is not None:
        return budget
    if gateway is None:
        return None
    return getattr(gateway, "_budget", None)


def _resolve_quota(gateway: Any, quota: Any) -> Any:
    if quota is not None:
        return quota
    if gateway is None:
        return None
    return getattr(gateway, "_token_quota", None)


async def observe_auxiliary_usage(
    gateway: Any = None,
    *,
    purpose: str,
    model: str = "",
    input_tokens: int = 0,
    output_tokens: int = 0,
    cached_tokens: int = 0,
    tenant_id: int | None = None,
    user_id: str | None = None,
    budget: Any = None,
    quota: Any = None,
) -> int:
    tokens = _int(input_tokens) + _int(output_tokens)
    if tokens <= 0:
        return 0

    if tenant_id is None:
        tenant = _runtime_tenant_id()
    else:
        try:
            from app.tools.context import to_tenant_int

            tenant = to_tenant_int(tenant_id)
        except Exception:  # noqa: BLE001
            tenant = _int(tenant_id)
    if user_id is None:
        user = _runtime_user_id()
    else:
        user = str(user_id or "")

    recorded = 0

    _budget = _resolve_budget(gateway, budget)
    if _budget is not None:
        try:
            await _budget.deduct(tenant, tokens)
            if tenant:
                recorded = tokens
        except Exception as exc:  # noqa: BLE001 — 旁路计量失败不能影响旁路调用
            logger.warning(
                "auxiliary usage: budget deduct failed (purpose=%s tenant=%s): %s",
                purpose,
                tenant,
                str(exc)[:160],
            )

    _quota = _resolve_quota(gateway, quota)
    if _quota is not None:
        try:
            await _quota.add(tenant, user, tokens)
        except Exception as exc:  # noqa: BLE001
            logger.warning(
                "auxiliary usage: token quota add failed (purpose=%s tenant=%s): %s",
                purpose,
                tenant,
                str(exc)[:160],
            )

    if recorded:
        logger.info(
            "auxiliary usage recorded: purpose=%s model=%s tokens=%d (in=%d out=%d cached=%d) tenant=%s",
            purpose,
            model or "-",
            tokens,
            _int(input_tokens),
            _int(output_tokens),
            _int(cached_tokens),
            tenant,
        )
    return recorded
