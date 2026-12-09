from __future__ import annotations

from collections.abc import Awaitable, Callable
from dataclasses import dataclass, field
from typing import Any


@dataclass
class CommandDef:

    name: str
    description: str
    handler: Callable[[str, Any], Awaitable[str]]


@dataclass
class CommandContext:

    history: list[dict[str, str]] = field(default_factory=list)
    model: str = ""
    temperature: float = 0.7
    system_prompt: str = ""
    metadata: dict[str, Any] = field(default_factory=dict)


class CommandRegistry:

    def __init__(self) -> None:
        self._commands: dict[str, CommandDef] = {}


    def register(
        self,
        name: str,
        description: str,
        handler: Callable[[str, Any], Awaitable[str]],
    ) -> None:
        self._commands[name] = CommandDef(
            name=name,
            description=description,
            handler=handler,
        )


    def get(self, name: str) -> CommandDef | None:
        return self._commands.get(name)

    def list_commands(self) -> list[CommandDef]:
        return sorted(self._commands.values(), key=lambda c: c.name)


    @staticmethod
    def parse(raw: str) -> tuple[str, str]:
        stripped = raw.strip()
        if stripped.startswith("/"):
            stripped = stripped[1:]
        parts = stripped.split(None, 1)
        name = parts[0] if parts else ""
        args = parts[1] if len(parts) > 1 else ""
        return name, args


    async def execute(
        self,
        raw: str,
        context: CommandContext | None = None,
    ) -> str:
        name, args = self.parse(raw)
        cmd = self._commands.get(name)
        if cmd is None:
            return f"Unknown command: /{name}. Type /help for available commands."
        return await cmd.handler(args, context)


registry = CommandRegistry()
