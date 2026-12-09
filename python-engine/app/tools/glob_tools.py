from __future__ import annotations

from typing import Any

from app.tools.registry import registry


async def glob_files(pattern: str, root: str = ".") -> dict[str, Any]:
    from app.backends.context import get_backend

    backend = get_backend()
    try:
        globbed = await backend.glob(pattern, path=root or ".")
    except ValueError:
        return {"error": "path escapes sandbox", "count": 0, "files": []}
    if globbed.error:
        return {"error": globbed.error, "count": 0, "files": []}

    matches: list[dict[str, Any]] = []
    for candidate in globbed.paths:
        info = await backend.stat(candidate)
        if info is None or not info.is_file:
            continue
        matches.append({"path": info.path, "size": info.size})

    return {"count": len(matches), "files": matches}


registry.register(
    name="glob_files",
    description="Find files matching a glob pattern (supports **, *, ?, [])",
    parameters={
        "type": "object",
        "properties": {
            "pattern": {
                "type": "string",
                "description": 'Glob pattern, e.g. "**/*.py", "src/**/*.go"',
            },
            "root": {
                "type": "string",
                "description": "Root directory to search from",
                "default": ".",
            },
        },
        "required": ["pattern"],
    },
    handler=glob_files,
    concurrency_safe=True,
)
