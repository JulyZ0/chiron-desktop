from __future__ import annotations

import hashlib
import hmac
import json
import os
from pathlib import Path
from typing import Any

PROTOCOL_VERSION = 2

MIN_COMPATIBLE_PROTOCOL = 1

REASON_TOKEN_TARGET_UNAVAILABLE = "token_target_unavailable"

MAX_FRAME_BYTES = 8 * 1024 * 1024

SIGNATURE_HEADER = "X-Chiron-Helper-Signature"

LOOPBACK = "127.0.0.1"

KEY_BYTES = 32

SOCKET_TIMEOUT_SECONDS = 30.0

PING_TIMEOUT_SECONDS = 2.0


_state_dir_override: Path | None = None


def set_state_dir(path: str | Path | None) -> None:
    global _state_dir_override
    _state_dir_override = Path(path) if path else None


def helper_state_dir() -> Path:
    if _state_dir_override is not None:
        return _state_dir_override
    base = os.environ.get("LOCALAPPDATA") or os.environ.get("TEMP") or os.getcwd()
    return Path(base) / "Chiron" / "isolation"


def key_path() -> Path:
    return helper_state_dir() / "helper.key"


def port_path() -> Path:
    return helper_state_dir() / "helper.port"


def sign(key: bytes, body: bytes) -> str:
    return hmac.new(key, body, hashlib.sha256).hexdigest()


def verify(key: bytes, body: bytes, provided: str | None) -> bool:
    if not provided:
        return False
    return hmac.compare_digest(sign(key, body), provided.strip().lower())


def encode_frame(payload: dict[str, Any]) -> bytes:
    return (json.dumps(payload, ensure_ascii=False, separators=(",", ":")) + "\n").encode()


def compatible(version: Any) -> bool:
    try:
        value = int(version)
    except (TypeError, ValueError):
        return False
    return MIN_COMPATIBLE_PROTOCOL <= value <= PROTOCOL_VERSION


def incompatible_reason(version: Any) -> str:
    if compatible(version):
        return ""
    return (
        f"提权助手协议版本 {version} 与引擎 {PROTOCOL_VERSION} 不兼容"
        f"（支持 {MIN_COMPATIBLE_PROTOCOL}..{PROTOCOL_VERSION}）——"
        "请在设置页停用后重新启用「受限令牌执行助手」，引擎会拉起当前版本的助手"
    )


def degrade_note(version: Any) -> str:
    if not compatible(version):
        return ""
    try:
        value = int(version)
    except (TypeError, ValueError):  # pragma: no cover - compatible() 已挡掉
        return ""
    if value >= PROTOCOL_VERSION:
        return ""
    return (
        f"提权助手协议版本 {value} 低于引擎 {PROTOCOL_VERSION}："
        "该助手只能用自身（可能已提权）的令牌起受限进程，无法按调用方身份降权；"
        f"请在设置页停用后重新启用助手升级到 v{PROTOCOL_VERSION}"
    )


def read_key(path: Path | None = None) -> bytes | None:
    target = path or key_path()
    try:
        raw = target.read_bytes()
    except OSError:
        return None
    if len(raw) < KEY_BYTES:
        return None
    return raw[:KEY_BYTES]


def write_key(key: bytes, path: Path | None = None) -> str:
    target = path or key_path()
    try:
        target.parent.mkdir(parents=True, exist_ok=True)
        with target.open("xb") as handle:
            handle.write(key)
    except FileExistsError:
        return ""
    except OSError as exc:
        return f"写入密钥失败: {exc}"

    detail = ""
    try:
        from app.isolation import win

        ok, err = win.grant_current_user_full_control(str(target))
        if not ok:
            detail = f"密钥文件 DACL 未收紧: {err}"
    except Exception as exc:  # noqa: BLE001 — 收紧失败不影响可用性，但要留痕
        detail = f"密钥文件 DACL 未收紧: {exc}"
    return detail


__all__ = [
    "KEY_BYTES",
    "LOOPBACK",
    "MAX_FRAME_BYTES",
    "MIN_COMPATIBLE_PROTOCOL",
    "PING_TIMEOUT_SECONDS",
    "PROTOCOL_VERSION",
    "REASON_TOKEN_TARGET_UNAVAILABLE",
    "SIGNATURE_HEADER",
    "SOCKET_TIMEOUT_SECONDS",
    "compatible",
    "degrade_note",
    "encode_frame",
    "helper_state_dir",
    "incompatible_reason",
    "key_path",
    "port_path",
    "read_key",
    "set_state_dir",
    "sign",
    "verify",
    "write_key",
]
