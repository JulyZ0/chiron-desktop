from __future__ import annotations

from collections.abc import Callable
from typing import Any, TypeVar

T = TypeVar("T")


class GlobalContainer:

    def __init__(self) -> None:
        self._factories: dict[type, tuple[Callable[..., Any], bool]] = {}
        self._singletons: dict[type, Any] = {}

    def register(
        self,
        interface: type[T],
        factory: Callable[[GlobalContainer], T],
        singleton: bool = True,
    ) -> None:
        self._factories[interface] = (factory, singleton)

    def resolve(self, interface: type[T]) -> T:
        if interface not in self._factories:
            raise KeyError(f"No factory registered for {interface.__name__}")

        factory, singleton = self._factories[interface]

        if singleton:
            if interface not in self._singletons:
                self._singletons[interface] = factory(self)
            cached: T = self._singletons[interface]
            return cached

        created: T = factory(self)
        return created

    def reset(self) -> None:
        self._factories.clear()
        self._singletons.clear()


_container: GlobalContainer | None = None


def get_container() -> GlobalContainer:
    global _container
    if _container is None:
        _container = GlobalContainer()
    return _container


def set_container(container: GlobalContainer) -> None:
    global _container
    _container = container


def reset_container() -> None:
    global _container
    if _container:
        _container.reset()
    _container = None
