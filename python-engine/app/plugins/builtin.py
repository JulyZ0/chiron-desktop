from __future__ import annotations

import logging
import shutil
from dataclasses import dataclass, field

from app.config import settings

logger = logging.getLogger(__name__)

BUILTIN_SOURCE = "builtin"

XERJ_DEFAULT_URL = "http://127.0.0.1:9200"


@dataclass(frozen=True)
class BuiltinPlugin:

    name: str
    command: str
    args: tuple[str, ...] = ()
    env: dict[str, str] = field(default_factory=dict)
    description: str = ""
    version: str = ""
    read_only: bool = True
    deny_tools: frozenset[str] = frozenset()
    install_hint: str = ""

    def resolve_command(self) -> str | None:
        return shutil.which(self.command)

    def is_available(self) -> bool:
        return self.resolve_command() is not None


def _xerj_plugins() -> list[BuiltinPlugin]:
    url = (getattr(settings, "xerj_mcp_url", "") or "").strip() or XERJ_DEFAULT_URL
    return [
        BuiltinPlugin(
            name="xerj",
            command="xerj",
            args=("mcp", "--disable-feedback"),
            env={"XERJ_URL": url, "XERJ_DISABLE_FEEDBACK": "true"},
            description="XERJ 只读代码检索（符号级搜索 / 跨项目参考实现 / 语义检索）",
            version="",
            read_only=True,
            deny_tools=frozenset({"field_report", "corpus_feedback"}),
            install_hint="https://xerj.org/docs/install （或 `xerj` 需在 PATH 上）",
        )
    ]


def builtin_plugins() -> list[BuiltinPlugin]:
    return [*_xerj_plugins()]


def available_builtin_plugins() -> list[BuiltinPlugin]:
    out: list[BuiltinPlugin] = []
    for plugin in builtin_plugins():
        if plugin.is_available():
            out.append(plugin)
        else:
            logger.info(
                "内置插件 %s 跳过：命令 %r 不在 PATH 上（安装：%s）",
                plugin.name,
                plugin.command,
                plugin.install_hint or "见插件文档",
            )
    return out


def builtin_commands() -> frozenset[str]:
    return frozenset(p.command for p in builtin_plugins() if p.command)


def builtin_names() -> frozenset[str]:
    return frozenset(p.name for p in builtin_plugins())
