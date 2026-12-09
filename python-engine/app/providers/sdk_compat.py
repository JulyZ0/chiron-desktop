from __future__ import annotations

import inspect
import logging
from typing import Any

logger = logging.getLogger(__name__)

_warned: set[str] = set()


def drop_unsupported_params(method: Any, kwargs: dict[str, Any]) -> dict[str, Any]:
    try:
        params = inspect.signature(method).parameters
    except (TypeError, ValueError):
        return kwargs
    if any(p.kind is inspect.Parameter.VAR_KEYWORD for p in params.values()):
        return kwargs

    dropped = sorted(key for key in kwargs if key not in params)
    for key in dropped:
        del kwargs[key]
    if dropped:
        name = ",".join(dropped)
        if name not in _warned:
            _warned.add(name)
            logger.warning(
                "SDK 方法 %s 不接受参数 %s —— 已省略，退化为服务端默认值"
                "（多为依赖升级后上游废弃了该参数，见 providers/sdk_compat.py）。",
                getattr(method, "__qualname__", method),
                name,
            )
    return kwargs
