from __future__ import annotations

from app.config import settings


def rkey(name: str) -> str:
    return f"{settings.redis_key_prefix}{name}"
