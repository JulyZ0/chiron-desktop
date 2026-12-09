from __future__ import annotations

import io

from PIL import Image

MAX_DIM = 1568
MAX_IMAGE_BYTES = 10 * 1024 * 1024
MAX_DECODE_PIXELS = 50_000_000
JPEG_QUALITY = 85

ACCEPTED: tuple[tuple[str, str, str], ...] = (
    ("image/png", ".png", "PNG"),
    ("image/jpeg", ".jpg", "JPEG"),
    ("image/gif", ".gif", "GIF"),
    ("image/webp", ".webp", "WebP"),
)

_MIME_TO_EXT = {mime: ext for mime, ext, _ in ACCEPTED}
_MIME_TO_LABEL = {mime: label for mime, _, label in ACCEPTED}
_LABELS = "/".join(label for _, _, label in ACCEPTED)


class ImageUnfit(Exception):  # noqa: N818 — 名字跟随 Reasonix 的 `ErrUnfit` 语义（"装不下就拒"）
    pass


def sniff_mime(raw: bytes) -> str:
    if raw.startswith(b"\x89PNG\r\n\x1a\n"):
        return "image/png"
    if raw[:3] == b"\xff\xd8\xff":
        return "image/jpeg"
    if raw[:4] == b"GIF8":
        return "image/gif"
    if len(raw) >= 12 and raw[:4] == b"RIFF" and raw[8:12] == b"WEBP":
        return "image/webp"
    return ""


def sniff_label(raw: bytes) -> str:
    return _MIME_TO_LABEL.get(sniff_mime(raw), "")


def ext_for(mime: str) -> str:
    return _MIME_TO_EXT.get((mime or "").lower().strip(), "")


def is_accepted(mime: str) -> bool:
    return ext_for(mime) != ""


def fit(raw: bytes, mime: str) -> tuple[bytes, str]:
    if not is_accepted(mime):
        raise ImageUnfit(f"no decoder for {mime or 'unknown'}; accepted: {_LABELS}")
    try:
        with Image.open(io.BytesIO(raw)) as image:
            width, height = image.size
            if width < 1 or height < 1:
                raise ImageUnfit("image declares no pixels")
            if width <= MAX_DIM and height <= MAX_DIM:
                return raw, mime
            if width * height > MAX_DECODE_PIXELS:
                raise ImageUnfit(
                    f"{width}x{height} is past the {MAX_DECODE_PIXELS}-pixel decode limit, "
                    "so it cannot be downscaled - shrink it first"
                )
            keep_lossless = mime in ("image/png", "image/gif")
            target = _scaled(width, height)
            frame = image.convert("RGBA" if keep_lossless else "RGB")
            frame = frame.resize(target, Image.Resampling.LANCZOS)
            out = io.BytesIO()
            if keep_lossless:
                frame.save(out, format="PNG", optimize=True)
                return out.getvalue(), "image/png"
            frame.save(out, format="JPEG", quality=JPEG_QUALITY)
            return out.getvalue(), "image/jpeg"
    except ImageUnfit:
        raise
    except Exception as exc:  # noqa: BLE001 - 解不开 = 无法证明尺寸，一律拒
        raise ImageUnfit(f"the bytes do not decode as {mime}: {exc}") from exc


def _scaled(width: int, height: int) -> tuple[int, int]:
    if width >= height:
        return MAX_DIM, max(height * MAX_DIM // width, 1)
    return max(width * MAX_DIM // height, 1), MAX_DIM
