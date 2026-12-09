from __future__ import annotations

import io
from typing import Any


def _reader(data: bytes) -> Any:
    from pypdf import PdfReader

    reader = PdfReader(io.BytesIO(data), strict=False)
    if getattr(reader, "is_encrypted", False):
        try:
            reader.decrypt("")
        except Exception:  # noqa: BLE001 — 解密失败不是这里要翻译的错误
            pass
    return reader


def extract_text(data: bytes, *, max_chars: int | None = None) -> str:
    reader = _reader(data)
    chunks: list[str] = []
    total = 0
    for page in reader.pages:
        piece = page.extract_text() or ""
        if piece:
            chunks.append(piece)
            total += len(piece)
        if max_chars is not None and total >= max_chars:
            break
    text = "\n".join(chunks)
    return text[:max_chars] if max_chars is not None else text


def page_count(data: bytes) -> int:
    return len(_reader(data).pages)


def metadata(data: bytes) -> dict[str, str]:
    raw = _reader(data).metadata
    if not raw:
        return {}
    return {str(key): str(value) for key, value in raw.items() if value is not None}
