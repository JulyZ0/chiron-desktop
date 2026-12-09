from __future__ import annotations

from typing import Any

from app.components.manager import ComponentManager, ComponentSpec

NAME = "pageindex"

COMPONENT = ComponentSpec(
    name=NAME,
    title="PageIndex",
    description="把长文档切成层级树并给出可追溯的章节索引，供知识库构建与引用定位使用",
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
