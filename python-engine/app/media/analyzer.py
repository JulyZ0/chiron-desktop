import asyncio
import logging
import os
from datetime import UTC, datetime
from typing import Any

logger = logging.getLogger(__name__)


async def analyze_image(
    image_url: str, prompt: str | None = None, gateway: Any = None
) -> dict[str, Any]:
    if not prompt:
        prompt = """请详细分析这张图片的内容，包括：
1. 主要对象和场景描述
2. 颜色、构图和风格
3. 可能的用途或含义
4. 任何文字内容（如有）

请用中文回答。"""

    if gateway is None:
        return {
            "success": False,
            "error": "no LLM gateway available: pass gateway=... (from app.tools.context.get_gateway)",
            "analyzed_at": datetime.now(UTC).isoformat(),
        }

    try:
        messages = [
            {
                "role": "user",
                "content": [
                    {"type": "text", "text": prompt},
                    {"type": "image_url", "image_url": {"url": image_url}},
                ],
            }
        ]

        model_name = os.getenv("VISION_MODEL", "gpt-4o")
        from app.providers.session_context import llm_session_scope, stable_key

        with llm_session_scope("media-analyze", key=stable_key(image_url)):
            response = await gateway.chat(messages, model=model_name)
        return {
            "success": True,
            "analysis": (
                response.content if hasattr(response, "content") else str(response)
            ),
            "model": getattr(response, "model", "unknown"),
            "analyzed_at": datetime.now(UTC).isoformat(),
        }
    except Exception as e:
        logger.error(f"Image analysis failed: {e}")
        return {
            "success": False,
            "error": str(e),
            "analyzed_at": datetime.now(UTC).isoformat(),
        }


_UNSUPPORTED_MEDIA_TYPES = {
    "video": "video metadata requires ffprobe (not installed); "
    "install ffmpeg/ffprobe and wire it here",
    "audio": "audio metadata requires ffprobe (not installed); "
    "install ffmpeg/ffprobe and wire it here",
}

_MAX_METADATA_BYTES = 32 * 1024 * 1024


async def _download(url: str) -> bytes:
    from app.http_client import shared_client

    async with shared_client(timeout=30.0, follow_redirects=True) as client:
        resp = await client.get(url)
        resp.raise_for_status()
        return resp.content


def _image_metadata(data: bytes) -> dict[str, Any]:
    import io

    from PIL import ExifTags, Image

    with Image.open(io.BytesIO(data)) as img:
        info: dict[str, Any] = {
            "format": img.format,
            "width": img.width,
            "height": img.height,
            "mode": img.mode,
        }
        raw_exif = getattr(img, "getexif", lambda: None)()
        if raw_exif:
            exif = {}
            for tag_id, value in raw_exif.items():
                name = ExifTags.TAGS.get(tag_id, str(tag_id))
                exif[name] = value if isinstance(value, (str, int, float)) else str(value)
            info["exif"] = exif
        return info


def _document_metadata(data: bytes, media_url: str) -> dict[str, Any]:
    lowered = media_url.lower()
    if lowered.endswith(".pdf") or data[:4] == b"%PDF":
        from app.media.pdf_text import metadata as pdf_metadata
        from app.media.pdf_text import page_count as pdf_page_count

        return {
            "format": "pdf",
            "pages": pdf_page_count(data),
            "doc_metadata": pdf_metadata(data),
        }
    if lowered.endswith(".docx") or data[:2] == b"PK":
        import io

        import docx

        d = docx.Document(io.BytesIO(data))
        return {
            "format": "docx",
            "paragraphs": len(d.paragraphs),
            "tables": len(d.tables),
        }
    try:
        text = data.decode("utf-8")
    except UnicodeDecodeError:
        return {"format": "binary", "bytes": len(data)}
    return {
        "format": "text",
        "lines": text.count("\n") + 1 if text else 0,
        "chars": len(text),
    }


async def extract_metadata(
    media_url: str, media_type: str, *, data: bytes | None = None
) -> dict[str, Any]:
    base = {
        "url": media_url,
        "type": media_type,
        "extracted_at": datetime.now(UTC).isoformat(),
    }

    if media_type in _UNSUPPORTED_MEDIA_TYPES:
        return {
            **base,
            "success": False,
            "available": False,
            "reason": _UNSUPPORTED_MEDIA_TYPES[media_type],
        }

    try:
        raw = data if data is not None else await _download(media_url)
        if len(raw) > _MAX_METADATA_BYTES:
            return {
                **base,
                "success": False,
                "error": f"file too large for metadata extraction ({len(raw)} bytes)",
            }

        if media_type == "image":
            detail = await asyncio.to_thread(_image_metadata, raw)
        elif media_type == "document":
            detail = await asyncio.to_thread(_document_metadata, raw, media_url)
        else:
            return {
                **base,
                "success": False,
                "available": False,
                "reason": f"unknown media_type: {media_type!r}",
            }

        return {**base, "success": True, "metadata": detail}
    except Exception as e:
        logger.error(f"Metadata extraction failed: {e}")
        return {**base, "success": False, "error": str(e)}
