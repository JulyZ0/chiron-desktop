#!/usr/bin/env python

from __future__ import annotations

import argparse
import asyncio
import inspect
import json
import sys
from pathlib import Path


# Windows CI 的 Python 默认 stdout 是 cp1252，中文 print 会直接
# UnicodeEncodeError 把脚本打成失败（本地 UTF-8 终端下看不出来）。
# 这里显式切到 UTF-8；workflow 里的 PYTHONUTF8=1 是第二道保险。
if hasattr(sys.stdout, "reconfigure"):
    sys.stdout.reconfigure(encoding="utf-8", errors="replace")
if hasattr(sys.stderr, "reconfigure"):
    sys.stderr.reconfigure(encoding="utf-8", errors="replace")
REPO_ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(REPO_ROOT / "python-engine"))

READONLY = {
    "read_file",
    "skill_list",
    "kb_list",
    "graph_templates",
    "agent_list",
    "agent_session_list",
    "git_status",
    "git_diff",
    "git_log",
    "git_branch",
    "glob_files",
    "grep_files",
    "browser_tab_list",
    "browser_get_state",
    "job_output",
}
DESTRUCTIVE = {
    "write_file",
    "edit_file",
    "shell_exec",
    "execute_python",
    "run_code",
    "persistent_shell",
    "git_commit",
    "forget",
    "remember",
    "media_create",
    "skill_install",
    "skill_generate",
    "job_kill",
    "forget_all",
}
NEEDS_EXTERNAL = {
    "browser_navigate",
    "browser_click",
    "browser_type",
    "browser_read",
    "browser_screenshot",
    "browser_scroll",
    "browser_tab_create",
    "browser_tab_switch",
    "browser_tab_close",
    "image_generate",
    "vision_analyze",
    "speech_to_text",
    "text_to_speech",
    "file_analyzer",
    "read_image",
    "kb_search",
    "rag_query",
    "memory_search",
    "recall",
    "web_fetch",
    "search_files",
    "agent_dispatch",
    "code_agent",
    "subagent",
    "read_subagent_result",
    "run_in_background",
    "workflow_run",
    "workflow_status",
    "graph_run",
    "graph_create",
    "prd_generate",
    "tech_design",
    "task_decompose",
    "requirement_validate",
}
NEEDS_INTERACTION = {"ask_user"}


def schema_param_names(schema: dict) -> tuple[set[str], set[str]]:
    props = schema.get("properties") or {}
    required = schema.get("required") or []
    return set(props.keys()), set(required)


def handler_signature(handler) -> tuple[set[str], set[str], bool]:
    sig = inspect.signature(handler)
    accepts: set[str] = set()
    required: set[str] = set()
    var_kw = False
    for pname, p in sig.parameters.items():
        if p.kind is inspect.Parameter.VAR_KEYWORD:
            var_kw = True
            continue
        if p.kind is inspect.Parameter.VAR_POSITIONAL:
            continue
        accepts.add(pname)
        if p.default is inspect.Parameter.empty:
            required.add(pname)
    return accepts, required, var_kw


def classify(name: str) -> str:
    if name in NEEDS_INTERACTION:
        return "interaction"
    if name in DESTRUCTIVE:
        return "destructive"
    if name in NEEDS_EXTERNAL:
        return "external"
    if name in READONLY:
        return "readonly"
    return "unknown"


async def call_readonly(names: list[str]) -> None:
    from app.tools.registry import registry

    try:
        from app.tools.sandbox import workspace_dir

        ws = workspace_dir()
        ws = str(ws() if callable(ws) else ws)
    except Exception:  # noqa: BLE001
        ws = "."
    print(f"  （沙箱根: {ws}）")

    safe_args: dict[str, dict] = {
        "mode_list": {},
        "skill_list": {},
        "kb_list": {},
        "graph_templates": {},
        "agent_list": {},
        "agent_session_list": {},
        "git_status": {"root": "."},
        "git_branch": {"root": "."},
        "git_log": {"root": ".", "limit": 1},
        "glob_files": {"pattern": "README*", "root": "."},
        "grep_files": {"query": "def ", "root": "."},
        "read_file": {"path": "README.md"},
        "search_files": {"root": "."},
        "job_output": {"job_id": "__nonexistent__"},
        "browser_tab_list": {},
        "browser_get_state": {},
    }
    print()
    print("── 只读工具实调 ──")
    for name in names:
        if name not in READONLY:
            continue
        args = safe_args.get(name)
        if args is None:
            print(f"  SKIP  {name:26} （无安全参数样例）")
            continue
        try:
            result = await registry.execute(name, args)
            err = result.get("error") if isinstance(result, dict) else None
            if err and ("not implemented" in str(err).lower() or "traceback" in str(err).lower()):
                print(f"  FAIL  {name:26} {str(err)[:90]}")
            else:
                head = json.dumps(result, ensure_ascii=False)[:90]
                print(f"  OK    {name:26} {head}")
        except Exception as e:  # noqa: BLE001 — 体检就是要抓全部异常
            print(f"  FAIL  {name:26} {type(e).__name__}: {e}")


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--call-readonly", action="store_true", help="额外实际调用只读工具")
    args = parser.parse_args()

    import app.tools  # noqa: F401
    from app.agent import modes
    from app.tools.registry import registry

    names = sorted(registry.list_names())
    print(f"注册工具总数: {len(names)}")

    problems: list[str] = []
    buckets = {"readonly": 0, "destructive": 0, "external": 0, "interaction": 0, "unknown": 0}

    for name in names:
        tool = registry.get(name)
        assert tool is not None
        kind = classify(name)
        buckets[kind] += 1

        if not tool.description or len(tool.description.strip()) < 8:
            problems.append(f"{name}: description 缺失或过短")
        if not isinstance(tool.parameters, dict) or not tool.parameters:
            problems.append(f"{name}: parameters 缺失")
            continue

        if tool.parameters.get("type") != "object":
            problems.append(f"{name}: parameters.type 应为 'object'（实际 {tool.parameters.get('type')!r}）")
        declared, declared_required = schema_param_names(tool.parameters)

        accepts, sig_required, var_kw = handler_signature(tool.handler)
        if not var_kw:
            extra = declared - accepts
            if extra:
                problems.append(
                    f"{name}: schema 声明了 handler 不接受的参数 {sorted(extra)} ⇒ 调用必 TypeError"
                )
        missing = sig_required - declared
        if missing:
            problems.append(
                f"{name}: handler 必填参数 {sorted(missing)} 未在 schema 声明 ⇒ LLM 无从传入，必然失败"
            )
        if declared_required - accepts and not var_kw:
            problems.append(f"{name}: schema 的 required 含 handler 不接受的参数")

    print(f"分级: 只读 {buckets['readonly']} / 破坏性 {buckets['destructive']} / "
          f"需外部 {buckets['external']} / 需交互 {buckets['interaction']} / 未分类 {buckets['unknown']}")

    print()
    print("── 模式工具集 ──")
    reg = set(names)
    for label, const in [
        ("CORE", modes.CORE_TOOL_NAMES),
        ("MINIMAL", modes.MINIMAL_TOOL_NAMES),
    ]:
        miss = sorted(set(const) - reg)
        print(f"  {label:15} {len(const):3} 个  " + ("OK" if not miss else f"缺失 {miss}"))
        if miss:
            problems.append(f"{label} 引用了未注册的工具: {miss}")

    print()
    if problems:
        print(f"── 发现 {len(problems)} 个问题 ──")
        for p in problems:
            print(f"  ✗ {p}")
    else:
        print("── 未发现问题 ──")

    if args.call_readonly:
        asyncio.run(call_readonly(names))

    return 1 if problems else 0


if __name__ == "__main__":
    raise SystemExit(main())
