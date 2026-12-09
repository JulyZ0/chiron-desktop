from __future__ import annotations

import base64
import json
import logging
import re
import uuid
from typing import Any

logger = logging.getLogger(__name__)

DATA_URL_RE = re.compile(
    r"data:(?P<mime>[A-Za-z0-9][A-Za-z0-9.+-]*/[A-Za-z0-9.+-]+);base64,(?P<payload>[A-Za-z0-9+/=]{64,})"
)

DEFAULT_MIN_BYTES = 8 * 1024
MAX_INLINE_BYTES = 8 * 1024 * 1024
TRUNCATION_MARK = "...(argument truncated)"

def _media_store() -> Any:
    from app.media.store import get_store

    return get_store()


def _attr(value: str) -> str:
    return (
        str(value)
        .replace("&", "&amp;")
        .replace('"', "&quot;")
        .replace("<", "&lt;")
        .replace(">", "&gt;")
    )


def _ext_for(mime: str) -> str:
    return {
        "image/png": ".png",
        "image/jpeg": ".jpg",
        "image/webp": ".webp",
        "image/gif": ".gif",
        "application/pdf": ".pdf",
        "audio/mpeg": ".mp3",
        "audio/wav": ".wav",
        "text/plain": ".txt",
    }.get(mime, ".bin")


async def _persist(name: str, data: bytes, mime: str) -> dict[str, Any] | None:
    asset_type = "image" if mime.startswith("image/") else "file"
    try:
        from app.tools.media import persist_to_library

        stored, reason = await persist_to_library(
            name,
            data,
            asset_type=asset_type,
            category="inline-history",
            mime_type=mime,
            tags=["inline-history"],
        )
        if stored:
            return stored
        logger.info("media offload fell back to engine-local store: %s", reason)
    except Exception as exc:  # noqa: BLE001 — 落库失败不阻断压缩
        logger.warning("media offload via gateway failed: %s", exc)

    try:
        asset = _media_store().write(
            name,
            data,
            asset_type=asset_type,
            category="inline-history",
            tags=["inline-history"],
            fmt=mime,
        )
        return {"id": asset.id, "file_url": asset.file_url}
    except Exception as exc:  # noqa: BLE001
        logger.warning("media offload local fallback failed: %s", exc)
        return None


async def _offload_one(mime: str, payload: str, approx_bytes: int) -> str:
    if approx_bytes > MAX_INLINE_BYTES:
        return (
            f'<media_omitted reason="too_large" mime="{_attr(mime)}" '
            f'bytes="{approx_bytes}" />'
        )
    try:
        data = base64.b64decode(payload, validate=True)
    except Exception:  # noqa: BLE001 — 坏 base64：留下痕迹，不猜内容
        return (
            f'<media_omitted reason="invalid_base64" mime="{_attr(mime)}" '
            f'bytes="{approx_bytes}" />'
        )

    name = f"inline-{uuid.uuid4().hex[:8]}{_ext_for(mime)}"
    stored = await _persist(name, data, mime)
    if not stored:
        return (
            f'<media_omitted reason="offload_failed" mime="{_attr(mime)}" '
            f'bytes="{len(data)}" />'
        )
    asset_id = str(stored.get("id") or stored.get("asset_id") or "")
    url = str(stored.get("file_url") or stored.get("url") or "")
    hint = "vision_analyze" if mime.startswith("image/") else "file_analyzer"
    return (
        f'<media_ref id="{_attr(asset_id)}" path="{_attr(url)}" '
        f'mime="{_attr(mime)}" bytes="{len(data)}" tool="{hint}" />'
    )


async def _rewrite_text(text: str, *, min_bytes: int) -> str:
    if "data:" not in text:
        return text
    pieces: list[str] = []
    cursor = 0
    hit = False
    for match in DATA_URL_RE.finditer(text):
        approx = len(match.group("payload")) * 3 // 4
        if approx < min_bytes:
            continue
        pieces.append(text[cursor : match.start()])
        pieces.append(await _offload_one(match.group("mime"), match.group("payload"), approx))
        cursor = match.end()
        hit = True
    if not hit:
        return text
    pieces.append(text[cursor:])
    return "".join(pieces)


async def _rewrite_content(content: Any, *, min_bytes: int) -> Any:
    if isinstance(content, str):
        return await _rewrite_text(content, min_bytes=min_bytes)
    if not isinstance(content, list):
        return content

    out: list[Any] = []
    for part in content:
        if not isinstance(part, dict):
            out.append(part)
            continue

        text = part.get("text")
        if isinstance(text, str):
            new_text = await _rewrite_text(text, min_bytes=min_bytes)
            out.append({**part, "text": new_text} if new_text != text else part)
            continue

        image = part.get("image_url")
        url = image.get("url") if isinstance(image, dict) else None
        if isinstance(url, str) and url.startswith("data:"):
            approx = len(url) * 3 // 4
            if approx >= min_bytes:
                out.append(
                    {
                        "type": "text",
                        "text": await _rewrite_text(url, min_bytes=min_bytes),
                    }
                )
                continue
        out.append(part)
    return out


async def offload_inline_media(
    messages: list[dict[str, Any]], *, min_bytes: int = DEFAULT_MIN_BYTES
) -> list[dict[str, Any]]:
    out: list[dict[str, Any]] = []
    changed = 0
    for msg in messages:
        content = msg.get("content")
        if isinstance(content, str):
            if "data:" not in content:
                out.append(msg)
                continue
        elif isinstance(content, list):
            if not any(isinstance(part, dict) for part in content):
                out.append(msg)
                continue
        else:
            out.append(msg)
            continue

        new_content = await _rewrite_content(content, min_bytes=min_bytes)
        if new_content != content:
            changed += 1
            out.append({**msg, "content": new_content})
        else:
            out.append(msg)
    if changed:
        logger.info("C2-c: offloaded inline media in %d message(s)", changed)
    return out




def _is_image_part(part: Any) -> bool:
    if not isinstance(part, dict):
        return False
    image = part.get("image_url")
    return isinstance(image, dict) and isinstance(image.get("url"), str)


def _visionless_note(model: str) -> str:
    return (
        f"[图片未交给模型：当前模型 {model} 不支持图片输入。"
        "如需理解图片内容，请调用 vision_analyze（传 image_url 或图片路径）。]"
    )


async def adapt_images_for_model(
    messages: list[dict[str, Any]], *, model: str
) -> list[dict[str, Any]]:
    from app.agent.model_capabilities import supports_vision

    if await supports_vision(model):
        return messages

    out: list[dict[str, Any]] = []
    changed = 0
    note = _visionless_note(model)
    for msg in messages:
        content = msg.get("content")
        if not isinstance(content, list):
            out.append(msg)
            continue
        replaced = False
        parts: list[Any] = []
        for part in content:
            if _is_image_part(part):
                parts.append({"type": "text", "text": note})
                replaced = True
                continue
            parts.append(part)
        if replaced:
            changed += 1
            out.append({**msg, "content": parts})
        else:
            out.append(msg)
    if changed:
        logger.info(
            "model %s cannot read images; replaced image parts in %d message(s)",
            model,
            changed,
        )
    return out




def _trim_values(value: Any, *, budget: int) -> Any:
    if isinstance(value, str):
        return value[:budget] + TRUNCATION_MARK if len(value) > budget else value
    if isinstance(value, list):
        return [_trim_values(item, budget=budget) for item in value]
    if isinstance(value, dict):
        return {key: _trim_values(item, budget=budget) for key, item in value.items()}
    return value


def _skeleton(raw: str, limit: int) -> str:
    try:
        parsed = json.loads(raw)
    except (json.JSONDecodeError, TypeError, ValueError):
        return _placeholder_json(raw, limit)

    text = json.dumps(_trim_values(parsed, budget=max(64, limit // 2)), ensure_ascii=False)
    if len(text) <= limit:
        return text
    if isinstance(parsed, dict):
        skeleton = json.dumps(
            {key: TRUNCATION_MARK for key in parsed}, ensure_ascii=False
        )
        if len(skeleton) <= limit:
            return skeleton
        keys_only = json.dumps(
            {"_keys": list(parsed), "_note": TRUNCATION_MARK}, ensure_ascii=False
        )
        if len(keys_only) <= limit:
            return keys_only
    return _placeholder_json(raw, limit)


def _placeholder_json(raw: str, limit: int) -> str:

    def build(keep: int) -> str:
        return json.dumps(
            {"_raw": raw[:keep], "_note": TRUNCATION_MARK}, ensure_ascii=False
        )

    text = build(len(raw))
    if len(text) <= limit:
        return text
    keep = max(0, len(raw) - (len(text) - limit))
    for _ in range(8):
        text = build(keep)
        if len(text) <= limit or keep == 0:
            break
        keep = max(0, keep - (len(text) - limit))
    if len(text) <= limit:
        return text
    return "{}"


def truncate_tool_call_arguments(
    messages: list[dict[str, Any]], cfg: Any
) -> list[dict[str, Any]]:
    limit = int(getattr(cfg, "arg_max_chars", 0) or 0)
    if limit <= 0:
        return messages

    out: list[dict[str, Any]] = []
    changed = 0
    for msg in messages:
        calls = msg.get("tool_calls")
        if msg.get("role") != "assistant" or not isinstance(calls, list) or not calls:
            out.append(msg)
            continue
        new_calls: list[Any] = []
        truncated_here = False
        for call in calls:
            args = call.get("arguments") if isinstance(call, dict) else None
            if isinstance(args, str) and len(args) > limit:
                new_calls.append({**call, "arguments": _skeleton(args, limit)})
                changed += 1
                truncated_here = True
            else:
                new_calls.append(call)
        out.append({**msg, "tool_calls": new_calls} if truncated_here else msg)
    if changed:
        logger.info("C2-c: truncated arguments of %d tool call(s) (limit=%d)", changed, limit)
    return out
