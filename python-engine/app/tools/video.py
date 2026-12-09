from __future__ import annotations

import asyncio
import base64
import logging
import shutil
import tempfile
import time
from pathlib import Path
from typing import Any

from app.tools.registry import registry

logger = logging.getLogger(__name__)

MAX_FRAMES_CAP = 12
EXTRACT_TIMEOUT = 60
JPEG_QSCALE = "3"

DEFAULT_PROMPT = "请描述这一帧的画面内容（对象、场景、可见文字）。用中文简明作答。"


def ffmpeg_binary() -> str | None:
    return shutil.which("ffmpeg")


def sample_timestamps(*, start: float, duration: float, max_frames: int) -> list[float]:
    frames = max(1, min(int(max_frames), MAX_FRAMES_CAP))
    if duration > 0:
        step = duration / frames
        return [round(start + step * index, 3) for index in range(frames)]
    return [round(start + index, 3) for index in range(frames)]


def ffmpeg_args(binary: str, source: Path, out_dir: Path, *, start: float, fps: float, max_frames: int) -> list[str]:
    return [
        binary,
        "-hide_banner",
        "-loglevel", "error",
        "-ss", f"{start:.3f}",
        "-i", str(source),
        "-vf", f"fps={fps:.6f}",
        "-frames:v", str(max_frames),
        "-q:v", JPEG_QSCALE,
        str(out_dir / "frame_%03d.jpg"),
    ]


def _data_url(frame: Path) -> str:
    return "data:image/jpeg;base64," + base64.b64encode(frame.read_bytes()).decode("ascii")


async def _extract_frames(
    binary: str, source: Path, out_dir: Path, *, start: float, fps: float, max_frames: int
) -> dict[str, Any]:
    from app.tools.exec_audit import (
        OUTCOME_ERROR,
        OUTCOME_OK,
        OUTCOME_TIMEOUT,
        record_execution,
    )
    from app.tools.sandbox import isolation_exec_argv, sandboxed_env

    args = ffmpeg_args(binary, source, out_dir, start=start, fps=fps, max_frames=max_frames)
    started = time.monotonic()
    try:
        exec_argv = isolation_exec_argv(args)
    except Exception as exc:  # noqa: BLE001 — fail-closed，不退回无隔离执行
        record_execution(
            tool="video_analyze",
            command=" ".join(args),
            outcome=OUTCOME_ERROR,
            reason=f"isolation unavailable: {exc}",
            duration_ms=int((time.monotonic() - started) * 1000),
        )
        return {"error": f"isolation unavailable: {exc}"}
    proc = await asyncio.create_subprocess_exec(
        *exec_argv,
        stdout=asyncio.subprocess.PIPE,
        stderr=asyncio.subprocess.PIPE,
        env=sandboxed_env(),
    )
    try:
        _stdout, stderr = await asyncio.wait_for(proc.communicate(), timeout=EXTRACT_TIMEOUT)
    except TimeoutError:
        proc.kill()
        record_execution(
            tool="video_analyze",
            command=" ".join(args),
            outcome=OUTCOME_TIMEOUT,
            reason=f"timeout after {EXTRACT_TIMEOUT}s",
            duration_ms=int((time.monotonic() - started) * 1000),
        )
        return {"error": f"ffmpeg timed out after {EXTRACT_TIMEOUT}s"}
    record_execution(
        tool="video_analyze",
        command=" ".join(args),
        outcome=OUTCOME_OK if proc.returncode == 0 else OUTCOME_ERROR,
        exit_code=proc.returncode,
        duration_ms=int((time.monotonic() - started) * 1000),
    )
    if proc.returncode != 0:
        return {"error": f"ffmpeg failed (exit {proc.returncode}): {stderr.decode('utf-8', 'replace')[:300]}"}
    return {}


async def video_analyze(
    path: str,
    prompt: str = DEFAULT_PROMPT,
    start: float = 0.0,
    duration: float = 0.0,
    max_frames: int = 6,
) -> dict[str, Any]:
    from app.media.analyzer import analyze_image
    from app.tools.context import get_gateway
    from app.tools.sandbox import safe_join

    try:
        source = safe_join(path)
    except ValueError:
        return {"error": "path escapes sandbox"}
    if not source.is_file():
        return {"error": f"file not found: {path}"}

    binary = ffmpeg_binary()
    if binary is None:
        return {
            "error": "ffmpeg not found on PATH",
            "hint": (
                "video_analyze needs the ffmpeg binary (no Python dependency is added for this). "
                "Install it in the engine image (e.g. `apt-get install -y ffmpeg`). "
                "Fallback without it: use vision_analyze on a still frame, or file_analyzer."
            ),
        }

    frames = sample_timestamps(start=start, duration=duration, max_frames=max_frames)
    fps = (len(frames) / duration) if duration > 0 else 1.0
    gateway = get_gateway()

    with tempfile.TemporaryDirectory(prefix="chiron_video_") as tmp:
        out_dir = Path(tmp)
        failed = await _extract_frames(
            binary, source, out_dir, start=start, fps=fps, max_frames=len(frames)
        )
        if failed:
            return failed
        extracted = sorted(out_dir.glob("frame_*.jpg"))
        if not extracted:
            return {"error": "no frames extracted (unsupported or corrupt video?)"}

        analyzed: list[dict[str, Any]] = []
        errors: list[str] = []
        for index, frame in enumerate(extracted):
            result = await analyze_image(_data_url(frame), prompt=prompt, gateway=gateway)
            timestamp = frames[index] if index < len(frames) else round(start + index, 3)
            if result.get("success"):
                analyzed.append(
                    {"timestamp_seconds": timestamp, "description": str(result.get("analysis", ""))}
                )
            else:
                errors.append(f"frame@{timestamp}s: {result.get('error', 'unknown error')}")

    out: dict[str, Any] = {
        "path": str(source),
        "frames_total": len(analyzed),
        "frames": analyzed,
    }
    if duration <= 0:
        out["note"] = (
            f"duration 未给：只覆盖了前 {len(frames)} 秒（每秒 1 帧）。"
            "需要覆盖全片请传 duration。"
        )
    if errors:
        out["errors"] = errors
    return out


registry.register(
    name="video_analyze",
    description=(
        "Sample frames from a video (needs ffmpeg in the image) and describe each frame with a "
        "vision model, returning time-stamped text. Use this to answer questions about video content."
    ),
    parameters={
        "type": "object",
        "properties": {
            "path": {"type": "string", "description": "Video path relative to the workspace root"},
            "prompt": {"type": "string", "description": "Per-frame analysis prompt"},
            "start": {"type": "number", "default": 0, "description": "Start offset in seconds"},
            "duration": {
                "type": "number",
                "default": 0,
                "description": "Seconds to cover (0 = first max_frames seconds, 1 fps)",
            },
            "max_frames": {
                "type": "integer",
                "default": 6,
                "description": f"Frames to sample (max {MAX_FRAMES_CAP})",
            },
        },
        "required": ["path"],
    },
    handler=video_analyze,
)
