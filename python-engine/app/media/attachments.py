from __future__ import annotations

import logging
from typing import Any

logger = logging.getLogger(__name__)

MAX_ATTACHMENT_CHARS = 8000
MAX_ATTACHMENT_BYTES = 20 * 1024 * 1024

_TEXT_EXTS = frozenset({
    "txt", "md", "csv", "json", "xml", "yaml", "yml", "py", "js", "ts", "go",
    "java", "c", "cpp", "h", "rs", "sh", "bat", "ps1", "sql", "html", "css",
    "toml", "ini", "cfg", "conf", "log",
})


def _display_name(att: dict[str, Any]) -> str:
    return str(att.get("name") or att.get("id") or "附件")


def is_image_attachment(att: dict[str, Any]) -> bool:
    if str(att.get("mime_type") or "").lower().startswith("image/"):
        return True
    return bool(att.get("is_image"))


async def _fetch_attachment(att: dict[str, Any]) -> tuple[bytes, str] | None:
    url = str(att.get("url") or "")
    if not url:
        return None
    if url.startswith("data:"):
        return _decode_data_url(url)
    try:
        from app.config import settings
        from app.http_client import shared_client
        from app.tools.ssrf import fetch_url_safe

        async with shared_client(
            timeout=settings.http_timeout_web, follow_redirects=False
        ) as client:
            resp = await fetch_url_safe(client, url)
            if resp.status_code != 200:
                logger.info("attachment fetch: %s -> HTTP %s", url, resp.status_code)
                return None
            data = resp.content[: MAX_ATTACHMENT_BYTES + 1]
            if len(data) > MAX_ATTACHMENT_BYTES:
                logger.info("attachment fetch: %s exceeds %d bytes", url, MAX_ATTACHMENT_BYTES)
                return None
            declared = str(att.get("mime_type") or "")
            mime = declared or (resp.headers.get("content-type", "") or "").split(";")[0].strip()
            return data, mime
    except Exception as exc:  # noqa: BLE001 — 取不回只是"这个附件这次用不了"
        logger.info("attachment fetch failed (%s): %s", url, exc)
        return None


def _decode_data_url(url: str) -> tuple[bytes, str] | None:
    import base64

    header, _, payload = url.partition(",")
    if not payload:
        return None
    mime = header[5:].split(";")[0] if header.startswith("data:") else ""
    try:
        data = base64.b64decode(payload, validate=False)
    except Exception:  # noqa: BLE001
        return None
    if not data or len(data) > MAX_ATTACHMENT_BYTES:
        return None
    return data, mime


def _image_data_url(data: bytes, mime: str, name: str) -> str | None:
    import base64

    from app.media.image_fit import ImageUnfit, fit, sniff_mime

    sniffed = sniff_mime(data) or mime
    try:
        data, mime = fit(data, sniffed)
    except ImageUnfit as exc:
        logger.info("attachment image %s unfit: %s", name, exc)
        return None
    return f"data:{mime};base64,{base64.b64encode(data).decode('ascii')}"




def _pdf_text(data: bytes) -> str:
    try:
        from app.media.pdf_text import extract_text as extract_pdf_text

        return extract_pdf_text(data)
    except Exception as exc:  # noqa: BLE001 — 解析失败按"提取不出"处理
        logger.info("attachment pdf extract failed: %s", exc)
        return ""


def _docx_text(data: bytes) -> str:
    try:
        import io

        import docx

        document = docx.Document(io.BytesIO(data))
        chunks = [p.text for p in document.paragraphs if p.text]
        for table in document.tables:
            for row in table.rows:
                cells = [cell.text.strip() for cell in row.cells]
                if any(cells):
                    chunks.append(" | ".join(cells))
        return "\n".join(chunks)
    except Exception as exc:  # noqa: BLE001
        logger.info("attachment docx extract failed: %s", exc)
        return ""


def _extract_text(data: bytes, mime: str, name: str) -> str:
    ext = name.rsplit(".", 1)[-1].lower() if "." in name else ""
    lowered = mime.lower()
    if lowered == "application/pdf" or ext == "pdf":
        text = _pdf_text(data)
    elif ext == "docx" or "wordprocessingml" in lowered:
        text = _docx_text(data)
    elif lowered.startswith("text/") or ext in _TEXT_EXTS:
        text = data.decode("utf-8", "replace")
    else:
        text = ""

    if not text.strip():
        return _unsupported_note(name, mime)
    snippet = text[:MAX_ATTACHMENT_CHARS]
    truncated = (
        f"\n... (已截断，仅显示前 {MAX_ATTACHMENT_CHARS} 字符)" if len(text) > MAX_ATTACHMENT_CHARS else ""
    )
    return f"===== 附件「{name}」内容 =====\n{snippet}{truncated}\n===== 附件结束 ====="


def _unsupported_note(name: str, mime: str) -> str:
    return (
        f"[附件「{name}」（{mime or '未知类型'}）无法直接提取文本。"
        "如需其内容，请用 file_analyzer 或相应工具按路径/URL 读取。]"
    )


def _unavailable_note(name: str) -> str:
    return f"[附件「{name}」本次未能取回（链接失效或不可达）；如需其内容请重新选择或提供文本。]"


def _visionless_note(name: str) -> str:
    return (
        f"[图片附件「{name}」未交给模型：当前模型不支持图片输入。"
        "如需理解图片内容，请调用 vision_analyze。]"
    )




async def to_content_parts(
    attachments: list[Any] | None, *, model: str = ""
) -> list[dict[str, Any]]:
    if not attachments:
        return []
    from app.agent.model_capabilities import supports_vision

    vision = await supports_vision(model) if model else True
    parts: list[dict[str, Any]] = []
    for raw in attachments:
        if not isinstance(raw, dict):
            continue
        name = _display_name(raw)
        fetched = await _fetch_attachment(raw)
        if fetched is None:
            parts.append({"type": "text", "text": _unavailable_note(name)})
            continue
        data, mime = fetched
        if is_image_attachment(raw):
            if not vision:
                parts.append({"type": "text", "text": _visionless_note(name)})
                continue
            data_url = _image_data_url(data, mime, name)
            if data_url is None:
                parts.append({"type": "text", "text": _unavailable_note(name)})
                continue
            parts.append({"type": "image_url", "image_url": {"url": data_url}})
            parts.append({"type": "text", "text": f"[图片附件：{name}]"})
            continue
        parts.append({"type": "text", "text": _extract_text(data, mime, name)})
    return parts


async def to_text(attachments: list[Any] | None) -> str:
    if not attachments:
        return ""
    blocks: list[str] = []
    for raw in attachments:
        if not isinstance(raw, dict):
            continue
        name = _display_name(raw)
        fetched = await _fetch_attachment(raw)
        if fetched is None:
            blocks.append(_unavailable_note(name))
            continue
        data, mime = fetched
        if is_image_attachment(raw):
            blocks.append(
                f"[图片附件：{name}]（本入口只能传文本，未交给模型；"
                "如需理解图片内容请调用 vision_analyze。）"
            )
            continue
        blocks.append(_extract_text(data, mime, name))
    return "\n\n".join(blocks)
