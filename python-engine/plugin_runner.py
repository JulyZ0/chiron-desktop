from __future__ import annotations

import importlib.util
import json
import sys
import traceback
from pathlib import Path

_HERE = Path(__file__).resolve().parent

_GUARD_MIN_VERSION = 2


def _load_code_guard():
    guard_path = _HERE / "app" / "tools" / "code_guard.py"
    spec = importlib.util.spec_from_file_location("code_guard", guard_path)
    if spec is None or spec.loader is None:  # pragma: no cover — 文件必然存在
        raise RuntimeError(f"cannot load code_guard from {guard_path}")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    _assert_guard_capable(module)
    return module


def _assert_guard_capable(guard) -> None:
    version = getattr(guard, "GUARD_API_VERSION", 0)
    if not isinstance(version, int) or version < _GUARD_MIN_VERSION:
        raise RuntimeError(
            f"plugin runner requires code_guard API >= {_GUARD_MIN_VERSION}, got {version!r} "
            "(stale guard would let re-export escapes through)"
        )
    for attr in ("check_static", "safe_builtins", "capability_reason"):
        if not callable(getattr(guard, attr, None)):
            raise RuntimeError(f"plugin runner: code_guard is missing {attr}()")


def _apply_resource_limits(max_memory_mb: int, max_cpu_seconds: float) -> None:
    try:
        import resource
    except ImportError:
        return
    try:
        mem_bytes = max_memory_mb * 1024 * 1024
        resource.setrlimit(resource.RLIMIT_AS, (mem_bytes, mem_bytes))
        cpu = (int(max_cpu_seconds), int(max_cpu_seconds) + 1)
        resource.setrlimit(resource.RLIMIT_CPU, cpu)
    except (ValueError, OSError):
        print("plugin_runner: setrlimit failed, falling back to parent timeout", file=sys.stderr)


def _run_plugin(guard, payload: dict) -> dict:
    plugin_name = payload.get("plugin_name", "<unknown>")
    code = payload.get("code", "")
    input_data = payload.get("input", {})

    if not code.strip():
        return {"success": False, "error": "plugin code is empty"}

    denied = guard.check_static(code)
    if denied:
        return {"success": False, "error": f"plugin blocked by static guard: {denied}"}

    safe_globals: dict = {
        "__builtins__": guard.safe_builtins(),
        "__name__": f"plugin_{plugin_name}",
        "__file__": f"/plugins/{plugin_name}/main.py",
    }
    local_ns: dict = {}

    exec(compile(code, f"<plugin:{plugin_name}>", "exec"), safe_globals, local_ns)  # noqa: S102 — 沙箱语义由 guard 约束

    main_fn = local_ns.get("main")
    if not callable(main_fn):
        return {"success": False, "error": "Plugin must export 'main(input)' function"}

    output = main_fn(input_data)
    return {"success": True, "output": output}


def _write_stdout(text: str) -> None:
    sys.stdout.buffer.write(text.encode("utf-8"))
    sys.stdout.buffer.flush()


def main() -> int:
    try:
        payload = json.loads(sys.stdin.buffer.read().decode("utf-8"))
    except (json.JSONDecodeError, UnicodeDecodeError) as e:
        _write_stdout(json.dumps({"success": False, "error": f"invalid runner payload: {e}"}))
        return 0

    try:
        _apply_resource_limits(
            max_memory_mb=int(payload.get("max_memory_mb", 256)),
            max_cpu_seconds=float(payload.get("max_cpu_seconds", 10.0)),
        )
    except (TypeError, ValueError):
        pass

    try:
        guard = _load_code_guard()
    except RuntimeError as e:
        _write_stdout(json.dumps({"success": False, "error": f"guard unavailable: {e}"},
                                 ensure_ascii=False))
        return 0
    try:
        result = _run_plugin(guard, payload)
    except RuntimeError as e:
        result = {"success": False, "error": str(e)}
    except Exception:  # noqa: BLE001 — 插件异常结构化返回，不崩溃 runner
        result = {"success": False, "error": traceback.format_exc(limit=5)}

    try:
        json.dumps(result, ensure_ascii=False)
    except (TypeError, ValueError):
        result = {
            "success": result.get("success", False),
            "output": str(result.get("output")) if "output" in result else None,
            "error": result.get("error") or "plugin output is not JSON-serializable (stringified)",
        }
    _write_stdout(json.dumps(result, ensure_ascii=False, default=str))
    return 0


if __name__ == "__main__":
    sys.exit(main())
