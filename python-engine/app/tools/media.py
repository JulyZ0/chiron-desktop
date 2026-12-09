from __future__ import annotations

import base64
import logging
import os
import re
from datetime import UTC, datetime
from typing import Any

from app.http_client import shared_client
from app.media.store import get_store
from app.tools.context import get_gateway, get_tenant_id, get_user_id
from app.tools.registry import registry
from app.tools.ssrf import assert_safe_url, fetch_url_safe

logger = logging.getLogger(__name__)


MAX_ASSET_BYTES = 32 * 1024 * 1024

MAX_NAME_CHARS = 200
MAX_TAGS_TOTAL_CHARS = 200
MAX_TAG_CHARS = 48
MAX_CATEGORY_CHARS = 48
MAX_PATH_DEPTH = 16

ASSET_TYPES: tuple[str, ...] = ("image", "video", "audio", "document", "file", "text")

_EXT_TO_TYPE: dict[str, str] = {
    ".png": "image", ".jpg": "image", ".jpeg": "image", ".gif": "image", ".webp": "image",
    ".bmp": "image", ".svg": "image", ".ico": "image", ".tif": "image", ".tiff": "image",
    ".mp4": "video", ".mov": "video", ".webm": "video", ".avi": "video", ".mkv": "video",
    ".mp3": "audio", ".wav": "audio", ".m4a": "audio", ".flac": "audio", ".ogg": "audio",
    ".aac": "audio",
    ".pdf": "document", ".doc": "document", ".docx": "document", ".xls": "document",
    ".xlsx": "document", ".ppt": "document", ".pptx": "document", ".odt": "document",
    ".ods": "document", ".odp": "document", ".rtf": "document", ".epub": "document",
    ".txt": "text", ".md": "text", ".markdown": "text", ".csv": "text", ".tsv": "text",
    ".json": "text", ".yaml": "text", ".yml": "text", ".xml": "text", ".log": "text",
    ".html": "text", ".htm": "text", ".css": "text", ".sql": "text", ".toml": "text",
    ".ini": "text", ".conf": "text", ".env": "text",
    ".py": "text", ".js": "text", ".ts": "text", ".jsx": "text", ".tsx": "text",
    ".vue": "text", ".go": "text", ".java": "text", ".c": "text", ".h": "text",
    ".cpp": "text", ".rs": "text", ".rb": "text", ".php": "text", ".sh": "text",
}

_EXT_TO_MIME: dict[str, str] = {
    ".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
    ".xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
    ".pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
    ".pdf": "application/pdf",
    ".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif",
    ".webp": "image/webp", ".svg": "image/svg+xml", ".bmp": "image/bmp",
    ".mp3": "audio/mpeg", ".wav": "audio/wav", ".m4a": "audio/mp4", ".flac": "audio/flac",
    ".mp4": "video/mp4", ".webm": "video/webm",
    ".csv": "text/csv", ".json": "application/json", ".md": "text/markdown",
    ".txt": "text/plain", ".html": "text/html", ".xml": "application/xml",
}


def _infer_mime(name: str, *, binary: bool) -> str:
    ext = os.path.splitext(name or "")[1].lower()
    if ext in _EXT_TO_MIME:
        return _EXT_TO_MIME[ext]
    return "application/octet-stream" if binary else "text/plain"


def _infer_asset_type(mime: str, name: str) -> str:
    m = (mime or "").lower()
    for prefix, kind in (("image/", "image"), ("video/", "video"), ("audio/", "audio")):
        if m.startswith(prefix):
            return kind
    if "pdf" in m or "document" in m or "officedocument" in m or "oasis" in m:
        return "document"
    ext = os.path.splitext(name or "")[1].lower()
    if ext in _EXT_TO_TYPE:
        return _EXT_TO_TYPE[ext]
    if m.startswith("text/") or "json" in m or "xml" in m:
        return "text"
    return "file" if m else "text"

MAX_DOWNLOAD_SIZE = 100 * 1024 * 1024


def _gateway_error_text(resp: Any) -> str:
    try:
        body = resp.json()
        if isinstance(body, dict):
            for key in ("error", "message", "detail"):
                value = body.get(key)
                if isinstance(value, str) and value.strip():
                    return value.strip()[:200]
    except Exception:  # noqa: BLE001 - 非 JSON 响应直接退回文本
        pass
    return str(getattr(resp, "text", "") or "").strip()[:200]


async def persist_to_library(
    name: str,
    data: bytes,
    *,
    asset_type: str,
    category: str = "generated",
    mime_type: str = "",
    tags: list[str] | None = None,
) -> tuple[dict[str, Any] | None, str]:
    from app.config import settings

    tenant_id = get_tenant_id()
    user_id = get_user_id()
    if not (settings.internal_token and tenant_id and user_id):
        return None, (
            "media library unreachable from this tool context "
            f"(internal_token={'set' if settings.internal_token else 'missing'}, "
            f"tenant_id={'set' if tenant_id else 'missing'}, "
            f"user_id={'set' if user_id else 'missing'})"
        )

    payload: dict[str, Any] = {
        "tenant_id": tenant_id,
        "user_id": user_id,
        "name": name,
        "type": asset_type,
        "category": category,
        "mime_type": mime_type,
        "tags": tags or [],
    }
    try:
        payload["content"] = data.decode("utf-8")
    except UnicodeDecodeError:
        payload["content_base64"] = base64.b64encode(data).decode("ascii")

    url = f"{settings.gateway_internal_url.rstrip('/')}/v1/internal/media/assets"
    try:
        async with shared_client(timeout=settings.http_timeout_long) as client:
            resp = await client.post(
                url,
                json=payload,
                headers={"X-Internal-Token": settings.internal_token},
            )
    except Exception as exc:  # noqa: BLE001 — 网络/超时：如实回退，但把原因带出去
        logger.warning("persist media asset to gateway failed: %s", exc)
        return None, f"media library call failed: {str(exc)[:200]}"

    if resp.status_code >= 400:
        reason = _gateway_error_text(resp)
        logger.warning("media library rejected asset (HTTP %d): %s", resp.status_code, reason)
        return None, f"media library rejected the asset (HTTP {resp.status_code}): {reason}"

    try:
        body = resp.json()
    except Exception as exc:  # noqa: BLE001 - 落库成功但响应不可解析：仍算失败（无法确认归属）
        return None, f"media library returned an unreadable response: {str(exc)[:120]}"
    asset = body.get("data", body) if isinstance(body, dict) else None
    if not isinstance(asset, dict):
        return None, "media library returned an unexpected payload"
    return asset, ""


def _decode_base64(raw: str) -> bytes:
    compact = "".join(raw.split())
    if not compact:
        raise ValueError("content_base64 is empty")
    try:
        return base64.b64decode(compact, validate=True)
    except Exception:
        padded = compact.rstrip("=")
        return base64.urlsafe_b64decode(padded + "=" * (-len(padded) % 4))


def _normalize_tags(tags: list[str] | None) -> list[str]:
    out: list[str] = []
    total = 0
    for raw in tags or []:
        tag = str(raw).strip()[:MAX_TAG_CHARS]
        if not tag or tag in out:
            continue
        extra = len(tag) + (1 if out else 0)
        if total + extra > MAX_TAGS_TOTAL_CHARS:
            break
        out.append(tag)
        total += extra
    return out


def _sanitize_filename(prompt: str) -> str:
    name = re.sub(r"[^a-zA-Z0-9 _\-]", "", prompt).strip()
    name = re.sub(r"\s+", "_", name)
    return name[:48] or "image"




def _read_workspace_asset(rel: str) -> tuple[bytes, str | None]:
    from app.tools.sandbox import safe_join

    try:
        target = safe_join(rel)
    except ValueError as exc:
        return b"", f"path is outside the sandbox workspace: {exc}"
    if not target.exists():
        return b"", (
            f"no such file in the workspace: {rel!r} — generate it first (e.g. with "
            "execute_python) and pass its path relative to the workspace"
        )
    if target.is_dir():
        return b"", f"{rel!r} is a directory; pass a single file"
    try:
        size = target.stat().st_size
    except OSError as exc:
        return b"", f"cannot stat {rel!r}: {exc}"
    if size > MAX_ASSET_BYTES:
        return b"", (
            f"asset too large: {size} bytes "
            f"(max {MAX_ASSET_BYTES // (1024 * 1024)} MB)"
        )
    try:
        return target.read_bytes(), None
    except OSError as exc:
        return b"", f"cannot read {rel!r}: {exc}"


async def media_create(
    name: str,
    content: str = "",
    type: str = "",
    category: str = "generated",
    tags: list[str] | None = None,
    content_base64: str = "",
    mime_type: str = "",
    from_workspace: str = "",
) -> dict[str, Any]:
    display_name = (name or "").strip()
    workspace_rel = (from_workspace or "").strip()
    if not display_name and workspace_rel:
        display_name = workspace_rel.replace("\\", "/").lstrip("/")
        while display_name.startswith("./"):
            display_name = display_name[2:]
    if not display_name:
        return {"error": "name is required (include an extension, e.g. 'report.docx')"}

    if "\\" in display_name:
        return {
            "error": (
                "name must use '/' as the only path separator (got a backslash in "
                f"{display_name!r}); e.g. 'reports/2024/q3.md'"
            )
        }
    if display_name.startswith("/"):
        return {
            "error": (
                f"name must be relative to the media library root, got {display_name!r} "
                "(drop the leading '/')"
            )
        }
    if display_name.endswith("/"):
        return {
            "error": (
                f"{display_name!r} ends with '/' — that is a folder, not a file. "
                "Pass a full path like 'dir/name.ext'."
            )
        }

    segments = display_name.split("/")
    if any(seg == "" for seg in segments):
        return {"error": f"name has an empty path segment: {display_name!r}"}
    if any(seg in (".", "..") for seg in segments):
        return {
            "error": (
                f"name must not contain '.' or '..' segments: {display_name!r}"
            )
        }
    if any(any(ord(ch) < 0x20 or ord(ch) == 0x7F for ch in seg) for seg in segments):
        return {"error": f"name must not contain control characters: {display_name!r}"}
    if len(segments) - 1 > MAX_PATH_DEPTH:
        return {
            "error": (
                f"name nests {len(segments) - 1} folders deep (max {MAX_PATH_DEPTH}); "
                "flatten the output instead"
            )
        }
    for seg in segments:
        if len(seg) > MAX_NAME_CHARS:
            return {
                "error": (
                    f"path segment {seg[:40]!r}… is too long: {len(seg)} chars "
                    f"(max {MAX_NAME_CHARS}; the media library column holds 255)"
                )
            }

    base_name = segments[-1]

    raw_content = content or ""
    raw_b64 = (content_base64 or "").strip()
    sources = [
        label
        for label, value in (
            ("content", raw_content),
            ("content_base64", raw_b64),
            ("from_workspace", workspace_rel),
        )
        if value
    ]
    if len(sources) > 1:
        return {
            "error": (
                f"provide only one of content / content_base64 / from_workspace "
                f"(got {', '.join(sources)})"
            )
        }
    if workspace_rel:
        data, read_error = _read_workspace_asset(workspace_rel)
        if read_error:
            return {"error": read_error}
        binary = True
    elif raw_b64:
        try:
            data = _decode_base64(raw_b64)
        except Exception:
            return {"error": "content_base64 is not valid base64"}
        binary = True
    elif raw_content:
        data = raw_content.encode("utf-8")
        binary = False
    else:
        return {"error": "one of content, content_base64 or from_workspace is required"}

    if len(data) > MAX_ASSET_BYTES:
        return {
            "error": (
                f"asset too large: {len(data)} bytes "
                f"(max {MAX_ASSET_BYTES // (1024 * 1024)} MB)"
            )
        }

    resolved_mime = (mime_type or "").strip() or _infer_mime(base_name, binary=binary)
    requested_type = (type or "").strip().lower()
    if requested_type and requested_type not in ASSET_TYPES:
        return {
            "error": f"unsupported type {type!r}; expected one of {', '.join(ASSET_TYPES)}"
        }
    resolved_type = requested_type or _infer_asset_type(resolved_mime, base_name)
    resolved_category = (str(category or "generated").strip() or "generated")[:MAX_CATEGORY_CHARS]
    safe_tags = _normalize_tags(tags)

    stored, reason = await persist_to_library(
        display_name,
        data,
        asset_type=resolved_type,
        category=resolved_category,
        mime_type=resolved_mime,
        tags=safe_tags,
    )
    if stored is not None:
        size = int(stored.get("size") or len(data))
        stored_path = str(stored.get("path") or display_name)
        return {
            "output": (
                f"Created '{stored_path}' in the media library "
                f"({size} bytes, type={resolved_type}). The user can open it from 媒体库 (Media)."
            ),
            "id": stored.get("id", ""),
            "name": stored.get("name", base_name),
            "path": stored_path,
            "parent_id": stored.get("parent_id", ""),
            "type": stored.get("type", resolved_type),
            "category": resolved_category,
            "mime_type": resolved_mime,
            "file_url": stored.get("file_url", ""),
            "size": size,
            "stored_in": "library",
        }

    asset = get_store().write(
        name=display_name,
        content=data,
        asset_type=resolved_type,
        category=resolved_category,
        tags=safe_tags,
        fmt=resolved_mime,
    )
    return {
        "output": (
            f"Created '{display_name}' in the **engine-local store only** ({asset.size} bytes) — "
            f"it is NOT in the media library, so the user will not find it under 媒体库. "
            f"Reason: {reason}"
        ),
        "id": asset.id,
        "name": asset.name,
        "type": asset.type,
        "category": asset.category,
        "mime_type": resolved_mime,
        "file_url": asset.file_url,
        "size": asset.size,
        "stored_in": "engine-local",
        "warning": reason,
    }


async def image_generate(
    prompt: str = "Generated Image",
    width: int = 800,
    height: int = 600,
    category: str = "generated",
) -> dict[str, Any]:
    width = max(64, min(width, 4096))
    height = max(64, min(height, 4096))

    api_url = os.getenv("IMAGE_GEN_API_URL", "").strip()
    api_key = os.getenv("IMAGE_GEN_API_KEY", "").strip()
    if not api_url:
        return {
            "error": "image generation not available: IMAGE_GEN_API_URL not configured"
        }

    try:
        from app.config import settings
        headers = {"Authorization": f"Bearer {api_key}"} if api_key else {}
        async with shared_client(timeout=settings.http_timeout_long) as client:
            resp = await client.post(
                api_url,
                json={"prompt": prompt, "width": width, "height": height},
                headers=headers,
            )
            resp.raise_for_status()
            data = resp.content
    except Exception as e:  # noqa: BLE001 — 生成失败如实返回，不伪造成功
        return {"error": f"image generation failed: {e}"}

    name = _sanitize_filename(prompt) + ".png"

    stored, reason = await persist_to_library(
        name, data, asset_type="image", category=category, mime_type="image/png"
    )
    if stored is not None:
        size = int(stored.get("size") or len(data))
        return {
            "output": f"Image generated: {name} ({size} bytes)",
            "id": stored.get("id", ""),
            "name": name,
            "type": "image",
            "format": "image/png",
            "width": width,
            "height": height,
            "category": category,
            "file_url": stored.get("file_url", ""),
            "size": size,
            "stored_in": "library",
        }

    asset = get_store().write(
        name=name,
        content=data,
        asset_type="image",
        category=category,
        fmt="image/png",
        width=width,
        height=height,
    )

    return {
        "output": (
            f"Image generated: {name} ({asset.size} bytes) — stored in the **engine-local store "
            f"only**, NOT in the media library. Reason: {reason}"
        ),
        "id": asset.id,
        "name": name,
        "type": "image",
        "format": "image/png",
        "width": width,
        "height": height,
        "category": category,
        "file_url": asset.file_url,
        "size": asset.size,
        "stored_in": "engine-local",
        "warning": reason,
    }


async def vision_analyze(
    image_url: str,
    prompt: str = "请详细描述这张图片的内容。",
    detail: str = "auto",
) -> dict[str, Any]:
    from app.media.analyzer import analyze_image

    result = await analyze_image(image_url, prompt=prompt, gateway=get_gateway())
    if result.get("success"):
        return result
    try:
        from app.config import settings

        if not image_url.startswith("data:"):
            assert_safe_url(image_url)

        async with shared_client(timeout=settings.http_timeout_web) as client:
            resp = await client.head(image_url, follow_redirects=False)
            content_type = resp.headers.get("content-type", "")
            if not content_type.startswith("image/"):
                return {"error": f"URL does not point to an image: {content_type}"}

        gateway = get_gateway()
        if gateway is None:
            return {"success": False, "error": "no LLM gateway bound in tool context"}
        model = os.getenv("VISION_MODEL", "gpt-4o")
        messages = [
            {
                "role": "user",
                "content": [
                    {"type": "text", "text": prompt},
                    {
                        "type": "image_url",
                        "image_url": {"url": image_url, "detail": detail},
                    },
                ],
            }
        ]
        response = await gateway.chat(messages, model=model)
        return {
            "success": True,
            "analysis": (
                response.content if hasattr(response, "content") else str(response)
            ),
            "model": model,
            "analyzed_at": datetime.now(UTC).isoformat(),
        }
    except Exception as e:
        logger.error(f"Vision analysis failed: {e}")
        return {"success": False, "error": str(e)}


async def speech_to_text(
    audio_url: str,
    language: str = "zh",
    prompt: str = "",
) -> dict[str, Any]:
    api_key = os.getenv("OPENAI_API_KEY", "")
    base_url = os.getenv("OPENAI_BASE_URL", "https://api.openai.com/v1")
    if not api_key:
        from app.config import settings

        api_key = settings.openai_api_key or settings.llm_api_key or ""
    if not api_key:
        return {
            "error": "speech_to_text not available: no OpenAI API key configured (set OPENAI_API_KEY)"
        }

    assert_safe_url(audio_url)

    try:
        from app.config import settings as s

        async with shared_client(timeout=s.http_timeout_long, follow_redirects=False) as client:
            resp = await fetch_url_safe(client, audio_url)
            resp.raise_for_status()
            audio_data = resp.content
            if len(audio_data) > MAX_DOWNLOAD_SIZE:
                return {"error": f"audio file too large: {len(audio_data)} bytes (max {MAX_DOWNLOAD_SIZE})"}

        whisper_url = f"{base_url.rstrip('/')}/audio/transcriptions"
        assert_safe_url(whisper_url)
        files = {"file": ("audio.wav", audio_data, resp.headers.get("content-type", "audio/wav"))}
        data = {"model": "whisper-1", "language": language, "response_format": "json"}
        if prompt:
            data["prompt"] = prompt

        async with shared_client(timeout=s.http_timeout_long) as client:
            whisper_resp = await client.post(
                whisper_url,
                headers={"Authorization": f"Bearer {api_key}"},
                files=files,
                data=data,
            )
            whisper_resp.raise_for_status()
            result = whisper_resp.json()

        return {
            "success": True,
            "text": result.get("text", ""),
            "language": language,
            "duration_seconds": result.get("duration", 0),
        }
    except Exception as e:
        logger.error(f"Speech to text failed: {e}")
        return {"error": f"speech_to_text failed: {e}"}


async def text_to_speech(
    text: str,
    voice: str = "alloy",
    model: str = "tts-1",
    speed: float = 1.0,
    output_format: str = "mp3",
) -> dict[str, Any]:
    api_key = os.getenv("OPENAI_API_KEY", "")
    base_url = os.getenv("OPENAI_BASE_URL", "https://api.openai.com/v1")
    if not api_key:
        from app.config import settings

        api_key = settings.openai_api_key or settings.llm_api_key or ""
    if not api_key:
        return {
            "error": "text_to_speech not available: no OpenAI API key configured (set OPENAI_API_KEY)"
        }

    from app.config import settings as s

    speed = max(0.25, min(speed, 4.0))
    valid_voices = {"alloy", "echo", "fable", "onyx", "nova", "shimmer"}
    if voice not in valid_voices:
        voice = "alloy"
    valid_formats = {"mp3", "opus", "aac", "flac", "wav"}
    if output_format not in valid_formats:
        output_format = "mp3"

    try:
        tts_url = f"{base_url.rstrip('/')}/audio/speech"
        assert_safe_url(tts_url)
        async with shared_client(timeout=s.http_timeout_long) as client:
            resp = await client.post(
                tts_url,
                headers={"Authorization": f"Bearer {api_key}"},
                json={
                    "model": model,
                    "input": text,
                    "voice": voice,
                    "speed": speed,
                    "response_format": output_format,
                },
            )
            resp.raise_for_status()
            audio_data = resp.content

        mime_map = {"mp3": "audio/mpeg", "opus": "audio/opus", "aac": "audio/aac", "flac": "audio/flac", "wav": "audio/wav"}
        data_url = f"data:{mime_map.get(output_format, 'audio/mpeg')};base64,{base64.b64encode(audio_data).decode('ascii')}"

        return {
            "success": True,
            "data_url": data_url,
            "format": output_format,
            "bytes": len(audio_data),
            "voice": voice,
            "text_length": len(text),
        }
    except Exception as e:
        logger.error(f"Text to speech failed: {e}")
        return {"error": f"text_to_speech failed: {e}"}


async def file_analyzer(
    file_url: str,
    analysis_type: str = "auto",
    custom_prompt: str = "",
) -> dict[str, Any]:
    assert_safe_url(file_url)

    from app.config import settings as s

    try:
        async with shared_client(timeout=s.http_timeout_long, follow_redirects=False) as client:
            resp = await fetch_url_safe(client, file_url)
            resp.raise_for_status()
            file_data = resp.content
            content_type = resp.headers.get("content-type", "")

        if len(file_data) > MAX_DOWNLOAD_SIZE:
            return {"error": f"file too large: {len(file_data)} bytes (max {MAX_DOWNLOAD_SIZE})"}

        is_image = content_type.startswith("image/") or analysis_type == "image"
        is_pdf = "pdf" in content_type or analysis_type == "pdf" or file_url.lower().endswith(".pdf")
        is_csv = "csv" in content_type or analysis_type == "csv" or file_url.lower().endswith(".csv")
        is_excel = "spreadsheet" in content_type or analysis_type in ("excel", "xlsx") or file_url.lower().endswith((".xlsx", ".xls"))

        if is_image and analysis_type != "text":
            b64 = base64.b64encode(file_data).decode("ascii")
            data_url = f"data:{content_type};base64,{b64}"
            return await vision_analyze(
                image_url=data_url,
                prompt=custom_prompt or "请详细分析这张图片的内容，包括主要对象、场景、文字（如有）。",
            )

        text = ""
        if is_pdf:
            from app.media.pdf_text import extract_text as extract_pdf_text

            text = extract_pdf_text(file_data)
        elif is_csv:
            text = file_data.decode("utf-8", errors="replace")
            lines = text.splitlines()
            if len(lines) > 50:
                text = "\n".join(lines[:50]) + f"\n\n... (共 {len(lines)} 行，仅显示前 50 行)"
        elif is_excel:
            import io

            import openpyxl

            wb = openpyxl.load_workbook(io.BytesIO(file_data), read_only=True, data_only=True)
            parts = []
            for sheet_name in wb.sheetnames:
                ws = wb[sheet_name]
                rows = list(ws.iter_rows(values_only=True))
                preview = rows[:20]
                parts.append(f"=== Sheet: {sheet_name} ({len(rows)} rows) ===")
                for row in preview:
                    parts.append(", ".join(str(c) if c is not None else "" for c in row))
            text = "\n".join(parts)
            wb.close()
        else:
            text = file_data.decode("utf-8", errors="replace")[:50000]

        if not text.strip():
            return {"error": "无法提取文件内容，不支持的格式或空文件"}

        gateway = get_gateway()
        if gateway is None:
            return {"error": "no LLM gateway bound in tool context"}
        model = os.getenv("VISION_MODEL", "gpt-4o")
        prompt_text = custom_prompt or f"""请分析以下文件内容：

{text[:30000]}

请提供：
1. 文件类型和概览
2. 主要内容摘要
3. 关键数据/发现
4. 可能的用途或建议"""
        response = await gateway.chat([{"role": "user", "content": prompt_text}], model=model)
        return {
            "success": True,
            "analysis": response.content if hasattr(response, "content") else str(response),
            "file_type": content_type,
            "text_length": len(text),
            "analyzed_at": datetime.now(UTC).isoformat(),
        }
    except Exception as e:
        logger.error(f"File analysis failed: {e}")
        return {"error": f"file_analyzer failed: {e}"}


registry.register(
    name="media_create",
    description=(
        "Create a downloadable asset in the media library — this is THE way to produce a file "
        "for the user: Markdown/CSV/JSON/code as plain text, images / Office documents as "
        "base64, or **a file you already generated in the workspace** by naming its path. "
        "The asset shows up under 媒体库 (Media) and can be downloaded. "
        "Do NOT write files to host paths via shell/python: that is sandboxed and the user cannot "
        "reach the result."
    ),
    parameters={
        "type": "object",
        "properties": {
            "name": {
                "type": "string",
                "description": (
                    "File name WITH extension, e.g. 'report.docx'. "
                    "Use '/' to nest it in folders — 'reports/2024/q3.md' creates the "
                    "reports/2024 folders and places the file inside them. "
                    "Pick a path that reflects the artifact's role (e.g. 'src/app.py', "
                    "'docs/design.md', 'data/export.csv') so the library stays navigable."
                ),
            },
            "content": {
                "type": "string",
                "description": "Text content. Omit when passing content_base64 or from_workspace.",
            },
            "content_base64": {
                "type": "string",
                "description": (
                    "Base64 of the raw bytes, for binary files (docx/xlsx/pptx/pdf/png…). "
                    "Line breaks and missing padding are tolerated."
                ),
            },
            "from_workspace": {
                "type": "string",
                "description": (
                    "Workspace-relative path of an existing file to publish, e.g. "
                    "'reports/q3.docx'. Use this after generating a file inside the workspace "
                    "(python-docx / openpyxl / shell) instead of base64-encoding its bytes — "
                    "the sandbox workspace is the only place the tool can read from. "
                    "Exactly one of content / content_base64 / from_workspace must be given."
                ),
            },
            "mime_type": {
                "type": "string",
                "description": "Optional MIME type; inferred from the file name when omitted.",
            },
            "type": {
                "type": "string",
                "enum": list(ASSET_TYPES),
                "description": "Asset kind; inferred from the file name / MIME when omitted.",
            },
            "category": {"type": "string", "default": "generated"},
            "tags": {"type": "array", "items": {"type": "string"}, "default": []},
        },
        "required": ["name"],
    },
    handler=media_create,
)

registry.register(
    name="image_generate",
    description="Generate an image from a text prompt (requires IMAGE_GEN_API_URL; fails loudly when unconfigured).",
    parameters={
        "type": "object",
        "properties": {
            "prompt": {"type": "string", "default": "Generated Image"},
            "width": {"type": "integer", "default": 800},
            "height": {"type": "integer", "default": 600},
            "category": {"type": "string", "default": "generated"},
        },
    },
    handler=image_generate,
)

registry.register(
    name="vision_analyze",
    description="Analyze an image using a vision-capable model (GPT-4V / Claude-3 Vision). Provide an image URL and optional prompt.",
    parameters={
        "type": "object",
        "properties": {
            "image_url": {"type": "string", "description": "Image URL (http/https or data:image)"},
            "prompt": {"type": "string", "default": "请详细描述这张图片的内容。"},
            "detail": {"type": "string", "enum": ["auto", "low", "high"], "default": "auto"},
        },
        "required": ["image_url"],
    },
    handler=vision_analyze,
)

registry.register(
    name="speech_to_text",
    description="Transcribe audio to text using Whisper API. Provide an audio URL and optional language code.",
    parameters={
        "type": "object",
        "properties": {
            "audio_url": {"type": "string", "description": "Audio file URL (http/https)"},
            "language": {"type": "string", "default": "zh", "description": "Audio language code (zh/en/ja)"},
            "prompt": {"type": "string", "default": "", "description": "Optional prompt to guide the model"},
        },
        "required": ["audio_url"],
    },
    handler=speech_to_text,
)

registry.register(
    name="text_to_speech",
    description="Convert text to speech audio using OpenAI TTS API. Returns a data URL with the audio content.",
    parameters={
        "type": "object",
        "properties": {
            "text": {"type": "string", "description": "Text to convert to speech"},
            "voice": {"type": "string", "enum": ["alloy", "echo", "fable", "onyx", "nova", "shimmer"], "default": "alloy"},
            "model": {"type": "string", "default": "tts-1"},
            "speed": {"type": "number", "default": 1.0, "description": "Speech speed (0.25-4.0)"},
            "output_format": {"type": "string", "enum": ["mp3", "opus", "aac", "flac", "wav"], "default": "mp3"},
        },
        "required": ["text"],
    },
    handler=text_to_speech,
)

registry.register(
    name="file_analyzer",
    description="Analyze a file (PDF, CSV, Excel, image, text) and extract its content and insights.",
    parameters={
        "type": "object",
        "properties": {
            "file_url": {"type": "string", "description": "File URL to analyze"},
            "analysis_type": {
                "type": "string",
                "enum": ["auto", "pdf", "csv", "image", "text", "excel"],
                "default": "auto",
                "description": "Force a specific analysis type",
            },
            "custom_prompt": {"type": "string", "default": "", "description": "Custom analysis prompt"},
        },
        "required": ["file_url"],
    },
    handler=file_analyzer,
)
