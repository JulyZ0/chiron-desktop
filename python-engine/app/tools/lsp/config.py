from __future__ import annotations

import os
import re
import shlex
from collections.abc import Mapping
from dataclasses import dataclass, field
from pathlib import Path

ENV_PREFIX = "CHIRON_LSP_"

DEFAULT_REQUEST_TIMEOUT = 20.0

DEFAULT_KILL_GRACE = 2.0

ENV_SUFFIX = "_ENV"

_LANGUAGE_RE = re.compile(r"^[a-z0-9][a-z0-9_.+-]*$")

LANGUAGE_BY_SUFFIX: dict[str, str] = {
    ".py": "python",
    ".pyi": "python",
    ".ts": "typescript",
    ".tsx": "typescript",
    ".mts": "typescript",
    ".cts": "typescript",
    ".js": "javascript",
    ".jsx": "javascript",
    ".mjs": "javascript",
    ".cjs": "javascript",
    ".go": "go",
    ".rs": "rust",
    ".java": "java",
    ".kt": "kotlin",
    ".cs": "csharp",
    ".rb": "ruby",
    ".php": "php",
    ".lua": "lua",
    ".swift": "swift",
    ".c": "c_cpp",
    ".h": "c_cpp",
    ".cc": "c_cpp",
    ".cpp": "c_cpp",
    ".hpp": "c_cpp",
    ".json": "json",
    ".jsonc": "json",
    ".yaml": "yaml",
    ".yml": "yaml",
    ".css": "css",
    ".html": "html",
}


class LspConfigError(RuntimeError):
    pass


@dataclass(frozen=True)
class LspServerConfig:

    language: str
    command: tuple[str, ...]
    extra_env: Mapping[str, str] = field(default_factory=dict)
    request_timeout: float = DEFAULT_REQUEST_TIMEOUT
    kill_grace: float = DEFAULT_KILL_GRACE


def normalize_language(language: str) -> str:
    key = (language or "").strip().lower().replace("-", "_").replace(" ", "_")
    if not key:
        raise LspConfigError("language 为空：请传入语言键（如 python / typescript）或指定可识别的文件扩展名")
    if not _LANGUAGE_RE.match(key):
        raise LspConfigError(
            f"language 不合法：{language!r}。只允许小写字母/数字与 `_ . + -`，"
            "例如 python、typescript、c_cpp"
        )
    return key


def env_var_name(language: str) -> str:
    return f"{ENV_PREFIX}{normalize_language(language).upper()}"


def language_for_path(path: str | Path) -> str:
    suffix = Path(path).suffix.lower()
    language = LANGUAGE_BY_SUFFIX.get(suffix)
    if language is None:
        raise LspConfigError(
            f"无法从扩展名推断语言：{Path(path).name!r}。请显式传 `language` "
            f"（已识别：{', '.join(sorted(set(LANGUAGE_BY_SUFFIX.values())))}）"
        )
    return language


def split_command(raw: str) -> tuple[str, ...]:
    text = (raw or "").strip()
    if not text:
        raise LspConfigError("语言服务器命令为空")
    if os.name == "nt":
        tokens = [token for token in shlex.split(text, posix=False) if token]
        parts = [_strip_quotes(token) for token in tokens]
    else:
        parts = shlex.split(text, posix=True)
    parts = [part for part in parts if part]
    if not parts:
        raise LspConfigError(f"语言服务器命令解析后为空：{raw!r}")
    return tuple(parts)


def _strip_quotes(token: str) -> str:
    if len(token) >= 2 and token[0] == token[-1] and token[0] in "\"'":
        return token[1:-1]
    return token


def parse_env_pairs(raw: str, *, var_name: str = "") -> dict[str, str]:
    pairs: dict[str, str] = {}
    for chunk in (raw or "").split(";"):
        item = chunk.strip()
        if not item:
            continue
        key, sep, value = item.partition("=")
        if not sep or not key.strip():
            raise LspConfigError(f"{var_name or '额外环境变量'} 格式应为 KEY=VALUE，实得 {item!r}")
        pairs[key.strip()] = value
    return pairs


def _read_float(environ: Mapping[str, str], name: str, default: float, *, minimum: float) -> float:
    raw = (environ.get(name) or "").strip()
    if not raw:
        return default
    try:
        value = float(raw)
    except ValueError:
        raise LspConfigError(f"{name} 必须是数字（秒），实得 {raw!r}") from None
    if value < minimum:
        raise LspConfigError(f"{name} 必须 >= {minimum:g}，实得 {value:g}")
    return value


def request_timeout(environ: Mapping[str, str] | None = None) -> float:
    env = os.environ if environ is None else environ
    return _read_float(env, f"{ENV_PREFIX}TIMEOUT", DEFAULT_REQUEST_TIMEOUT, minimum=0.1)


def kill_grace(environ: Mapping[str, str] | None = None) -> float:
    env = os.environ if environ is None else environ
    return _read_float(env, f"{ENV_PREFIX}KILL_GRACE", DEFAULT_KILL_GRACE, minimum=0.01)


def load_server_config(
    language: str,
    environ: Mapping[str, str] | None = None,
) -> LspServerConfig:
    env = os.environ if environ is None else environ
    key = normalize_language(language)
    var = env_var_name(key)
    raw = (env.get(var) or "").strip()
    if not raw:
        raise LspConfigError(
            f"未配置语言服务器（language={key!r}）：请设置环境变量 {var}=<启动命令>，"
            f"例如 {var}=pylsp --stdio。本工具不内置、也不猜测任何第三方语言服务器的命令。"
        )
    command = split_command(raw)
    extra_env = parse_env_pairs(env.get(f"{var}{ENV_SUFFIX}", ""), var_name=f"{var}{ENV_SUFFIX}")
    return LspServerConfig(
        language=key,
        command=command,
        extra_env=extra_env,
        request_timeout=request_timeout(env),
        kill_grace=kill_grace(env),
    )
