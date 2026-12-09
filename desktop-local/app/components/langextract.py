from __future__ import annotations

from typing import Any

from app.components.manager import ComponentManager, ComponentSpec

NAME = "langextract"

COMPONENT = ComponentSpec(
    name=NAME,
    title="LangExtract",
    description="结构化字段抽取（实体 / 关系 / 自定义 schema），供本地抽取流水线调用",
)


def spec() -> ComponentSpec:
    return COMPONENT


def install(manager: ComponentManager) -> dict[str, Any]:
    return manager.install(NAME)


def start(manager: ComponentManager, *, health_timeout: float | None = None) -> dict[str, Any]:
    return manager.start(NAME, health_timeout=health_timeout)


def stop(manager: ComponentManager) -> dict[str, Any]:
    return manager.stop(NAME)


def remove(manager: ComponentManager) -> dict[str, Any]:
    return manager.remove(NAME)


def status(manager: ComponentManager) -> dict[str, Any]:
    return manager.status(NAME)


__all__ = ["COMPONENT", "NAME", "install", "remove", "spec", "start", "status", "stop"]
