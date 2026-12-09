from __future__ import annotations

import ast
import builtins as _b
import types as _types
from collections.abc import Callable
from typing import Any, NoReturn

GUARD_API_VERSION = 2

DANGEROUS_MODULES = {
    "os",
    "subprocess",
    "sys",
    "ctypes",
    "socket",
    "importlib",
    "pathlib",
    "shutil",
    "tempfile",
    "glob",
    "atexit",
    "signal",
    "multiprocessing",
    "pickle",
    "marshal",
    "dbm",
    "shelve",
    "asyncio.tasks",
    "asyncio.subprocess",
    "http.client",
    "urllib",
    "requests",
    "telnetlib",
    "ftplib",
    "smtplib",
    "imaplib",
    "poplib",
    "builtins",
    "gc",
    "inspect",
    "types",
    "_thread",
    "fcntl",
    "pty",
    "resource",
    "mmap",
    "runpy",
}

DANGEROUS_MODULE_ROOTS = frozenset(
    {
        "os",
        "sys",
        "subprocess",
        "socket",
        "importlib",
        "ctypes",
        "shutil",
        "pathlib",
        "tempfile",
        "multiprocessing",
        "pickle",
        "marshal",
        "signal",
        "atexit",
    }
)

BLOCKED_REEXPORT_NAMES = frozenset(
    {
        "system",
        "popen",
        "spawn",
        "spawnl",
        "spawnv",
        "spawnve",
        "execv",
        "execve",
        "execl",
        "fork",
        "forkpty",
        "posix_spawn",
        "__import__",
        "import_module",
        "load_module",
        "open_code",
    }
)

DANGEROUS_CALLS = {
    "open",
    "exec",
    "eval",
    "compile",
    "__import__",
    "input",
    "breakpoint",
}

DANGEROUS_ATTR_PATHS = (
    "os.system",
    "os.popen",
    "os.startfile",
    "os.remove",
    "os.rename",
    "os.chdir",
    "os.mkdir",
    "os.makedirs",
    "sys.exit",
    "subprocess.run",
    "subprocess.Popen",
    "subprocess.call",
    "socket.socket",
    "shutil.rmtree",
    "shutil.copy",
    "shutil.move",
    "pathlib.Path",
)

BLOCKED_SUBCLASS_ATTRS = frozenset(
    {
        "__class__",
        "__subclasses__",
        "__base__",
        "__bases__",
        "__mro__",
        "__dict__",
        "__globals__",
        "__closure__",
        "__code__",
        "__getattribute__",
        "__build_class__",
    }
)


def _dotted_name(node: ast.AST) -> str | None:
    parts: list[str] = []
    current: ast.AST = node
    while isinstance(current, ast.Attribute):
        parts.append(current.attr)
        current = current.value
    if isinstance(current, ast.Name):
        parts.append(current.id)
        return ".".join(reversed(parts))
    return None


def _attribute_chain_reason(node: ast.Attribute) -> str | None:
    dotted = _dotted_name(node)
    if not dotted:
        return None
    parts = dotted.split(".")
    for segment in parts[1:]:
        if segment in DANGEROUS_MODULE_ROOTS:
            return (
                f"attribute path '{dotted}' reaches blocked module '{segment}' "
                "(re-export escape)"
            )
    if len(parts) > 1 and parts[-1] in BLOCKED_REEXPORT_NAMES:
        return f"attribute path '{dotted}' exposes blocked capability '{parts[-1]}'"
    if dotted in DANGEROUS_ATTR_PATHS:
        return f"call '{dotted}()' is not allowed — use tools.* instead"
    return None


def _module_blocked(name: str) -> bool:
    if not name:
        return False
    parts = name.split(".")
    return any(".".join(parts[: i + 1]) in DANGEROUS_MODULES for i in range(len(parts)))


def check_static(code: str) -> str | None:
    try:
        tree = ast.parse(code)
    except SyntaxError:
        return None

    for node in ast.walk(tree):
        if isinstance(node, ast.Import):
            for alias in node.names:
                if _module_blocked(alias.name):
                    return f"module '{alias.name}' is not allowed — use tools.* instead"
        if isinstance(node, ast.ImportFrom):
            if _module_blocked(node.module or ""):
                return f"module '{node.module}' is not allowed — use tools.* instead"
            for alias in node.names:
                combined = f"{node.module}.{alias.name}" if node.module else alias.name
                if _module_blocked(combined):
                    return f"name '{combined}' is not allowed — use tools.* instead"

        if isinstance(node, ast.Call):
            fn = node.func
            if isinstance(fn, ast.Name) and fn.id in DANGEROUS_CALLS:
                return f"call '{fn.id}()' is not allowed — use tools.* instead"
            if isinstance(fn, ast.Attribute) and isinstance(fn.value, ast.Name):
                attr_path = f"{fn.value.id}.{fn.attr}"
                if attr_path in DANGEROUS_ATTR_PATHS:
                    return f"call '{attr_path}()' is not allowed — use tools.* instead"

        if isinstance(node, ast.Attribute):
            if node.attr in BLOCKED_SUBCLASS_ATTRS:
                return f"attribute '{node.attr}' is not allowed (object introspection)"
            chain_reason = _attribute_chain_reason(node)
            if chain_reason:
                return chain_reason

    return None


SAFE_IMPORTS = frozenset(
    {
        "json",
        "math",
        "random",
        "datetime",
        "re",
        "collections",
        "itertools",
        "typing",
        "time",
        "functools",
        "decimal",
        "string",
        "asyncio",
    }
)
BLOCKED_BUILTINS = frozenset({"open", "exec", "eval", "compile", "input", "breakpoint"})
BLOCKED_REFLECTIVE = frozenset(
    {"getattr", "setattr", "delattr", "dir", "vars", "locals", "globals"}
)


def _make_blocked_builtin(name: str) -> Callable[..., Any]:
    def _blocked(*_args: Any, **_kwargs: Any) -> NoReturn:  # noqa: ANN002, ANN003 — 桩函数
        raise RuntimeError(f"blocked by runtime guard: {name}()")

    return _blocked


def capability_reason(name: str, value: Any) -> str | None:
    if name in BLOCKED_REEXPORT_NAMES:
        return f"attribute '{name}' exposes a blocked capability"
    if isinstance(value, _types.ModuleType):
        module_name = getattr(value, "__name__", "") or ""
        root = module_name.split(".")[0]
        if root not in SAFE_IMPORTS or _module_blocked(module_name):
            return f"module '{module_name}' is not allowed (re-export of blocked module)"
        return None
    owner = getattr(value, "__module__", None)
    if isinstance(owner, str) and owner:
        if owner.split(".")[0] in DANGEROUS_MODULE_ROOTS:
            return f"object from blocked module '{owner}' is not allowed"
    return None


class _GuardedModule:

    __slots__ = ("_guarded_target",)

    def __init__(self, module: _types.ModuleType) -> None:
        object.__setattr__(self, "_guarded_target", module)

    def __getattr__(self, name: str) -> Any:
        target = object.__getattribute__(self, "_guarded_target")
        value = getattr(target, name)
        reason = capability_reason(name, value)
        if reason:
            raise RuntimeError(
                f"blocked by runtime guard: {target.__name__}.{name} — {reason}"
            )
        if isinstance(value, _types.ModuleType):
            return _GuardedModule(value)
        return value

    def __setattr__(self, name: str, value: Any) -> NoReturn:
        raise RuntimeError(f"blocked by runtime guard: cannot set attribute {name!r}")

    def __repr__(self) -> str:
        target = object.__getattribute__(self, "_guarded_target")
        return f"<guarded module {target.__name__!r}>"


def safe_builtins() -> dict[str, Any]:
    orig = vars(_b).copy()
    real_import = orig["__import__"]

    def _guarded_import(
        name: str,
        globals: Any = None,
        locals: Any = None,
        fromlist: Any = (),
        level: int = 0,
    ) -> Any:  # noqa: A002
        root = (name or "").split(".")[0]
        if root in SAFE_IMPORTS and not _module_blocked(name):
            module = real_import(name, globals, locals, fromlist, level)
            return _GuardedModule(module) if isinstance(module, _types.ModuleType) else module
        raise RuntimeError(f"blocked by runtime guard: import '{name}'")

    for name in BLOCKED_BUILTINS:
        orig[name] = _make_blocked_builtin(name)

    for name in BLOCKED_REFLECTIVE:
        orig[name] = _make_blocked_builtin(name)

    orig["__import__"] = _guarded_import

    orig.pop("__builtins__", None)

    return orig
