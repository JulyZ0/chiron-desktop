from __future__ import annotations

import asyncio
import importlib
import importlib.util
import io
import logging
import threading
from typing import Any

from fastapi import APIRouter, File, Form, HTTPException, UploadFile

from app.config import settings

logger = logging.getLogger(__name__)

router = APIRouter(tags=["audio"])

MAX_AUDIO_BYTES = 25 * 1024 * 1024

_READ_CHUNK = 1 * 1024 * 1024

_MODULE_NAME = "faster_whisper"

_model: Any = None
_model_name = ""
_model_lock = threading.Lock()

_semaphore: asyncio.Semaphore | None = None


def _get_semaphore() -> asyncio.Semaphore:
    global _semaphore
    if _semaphore is None:
        _semaphore = asyncio.Semaphore(1)
    return _semaphore


def _module_missing_reason() -> str:
    if not settings.speech_local_enabled:
        return "本地语音转写已被 SPEECH_LOCAL_ENABLED 关闭"
    if importlib.util.find_spec(_MODULE_NAME) is None:
        return (
            "引擎环境缺少 faster-whisper（本地语音转写依赖）。"
            "请在引擎 venv 中安装 requirements.txt 所声明的依赖后重启引擎。"
        )
    return ""


def _load_model() -> Any:
    global _model, _model_name
    wanted = (settings.speech_local_model or "small").strip() or "small"
    with _model_lock:
        if _model is not None and _model_name == wanted:
            return _model
        module = importlib.import_module(_MODULE_NAME)
        model_dir = (settings.speech_local_model_dir or "").strip()
        kwargs: dict[str, Any] = {
            "device": (settings.speech_local_device or "cpu").strip() or "cpu",
            "compute_type": (settings.speech_local_compute_type or "int8").strip() or "int8",
        }
        if model_dir:
            kwargs["download_root"] = model_dir
        logger.info(
            "loading local speech model: model=%s device=%s compute_type=%s",
            wanted,
            kwargs["device"],
            kwargs["compute_type"],
        )
        _model = module.WhisperModel(wanted, **kwargs)
        _model_name = wanted
        return _model


def _transcribe_sync(data: bytes, language: str) -> dict[str, Any]:
    model = _load_model()
    segments, info = model.transcribe(
        io.BytesIO(data),
        language=(language or "").strip() or None,
        vad_filter=True,
        beam_size=5,
    )
    text = "".join(seg.text for seg in segments).strip()
    return {
        "text": text,
        "language": getattr(info, "language", "") or "",
        "duration": float(getattr(info, "duration", 0.0) or 0.0),
    }


async def _read_limited(file: UploadFile) -> bytes:
    buf = bytearray()
    while True:
        chunk = await file.read(_READ_CHUNK)
        if not chunk:
            break
        buf.extend(chunk)
        if len(buf) > MAX_AUDIO_BYTES:
            raise HTTPException(
                status_code=413,
                detail=f"音频过大（上限 {MAX_AUDIO_BYTES // (1024 * 1024)} MB），请缩短录音后重试",
            )
    return bytes(buf)


@router.get("/v1/audio/availability")
async def availability() -> dict[str, Any]:
    reason = _module_missing_reason()
    return {
        "available": not reason,
        "reason": reason,
        "model": (settings.speech_local_model or "small").strip() or "small",
        "loaded": _model is not None,
    }


@router.post("/v1/audio/transcribe")
async def transcribe(
    file: UploadFile = File(...),
    language: str = Form(""),
) -> dict[str, Any]:
    reason = _module_missing_reason()
    if reason:
        raise HTTPException(status_code=503, detail=reason)

    data = await _read_limited(file)
    if not data:
        raise HTTPException(status_code=400, detail="音频为空")

    try:
        async with _get_semaphore():
            result = await asyncio.to_thread(_transcribe_sync, data, language)
    except HTTPException:
        raise
    except Exception as exc:  # noqa: BLE001 — 解码/模型/磁盘错误统一转成可读的 500
        logger.error("local speech transcription failed: %s: %s", type(exc).__name__, exc)
        raise HTTPException(
            status_code=500,
            detail="音频解码或转写失败（详见引擎日志）",
        ) from exc

    logger.info(
        "local speech transcribed: bytes=%d duration=%.1fs language=%s chars=%d",
        len(data),
        result["duration"],
        result["language"],
        len(result["text"]),
    )
    return result
