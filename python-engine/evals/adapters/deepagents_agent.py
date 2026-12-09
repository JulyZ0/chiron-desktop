from __future__ import annotations

import argparse
import asyncio
import json
import sys
import time
from pathlib import Path
from typing import Any

from evals.assertions import Observation
from evals.firmware import Task, load_suite, select_tasks
from evals.observe import _strip_thinking
from evals.report import build_report
from evals.runner import EvalRunner

SYSTEM_PROMPT = (
    "You are a capable coding agent working in a sandboxed workspace. "
    "Use the available tools to read and modify files. Be concise in your final answer."
)


def _import_deepagents() -> tuple[Any, Any, Any]:
    try:
        from deepagents import create_deep_agent  # type: ignore[import-not-found]
        from deepagents.backends import FilesystemBackend  # type: ignore[import-not-found]
        from langchain_core.messages import HumanMessage  # type: ignore[import-not-found]
    except ImportError as exc:  # pragma: no cover — 取决于可选环境
        raise SystemExit(
            "对比评测需要 deepagents 的依赖（langchain / langgraph / deepagents）。\n"
            "它们**不在**主依赖清单里（E3 的前置：独立可选环境）。参考安装：\n"
            "  pip install -e vendor/deepagents/libs/deepagents langchain-openai\n"
            f"原始错误：{exc}"
        ) from exc
    return create_deep_agent, FilesystemBackend, HumanMessage


def _text_of(content: Any) -> str:
    if isinstance(content, str):
        return content
    if isinstance(content, list):
        parts: list[str] = []
        for block in content:
            if isinstance(block, str):
                parts.append(block)
            elif isinstance(block, dict) and block.get("type") == "text":
                parts.append(str(block.get("text", "")))
        return "".join(parts)
    return str(content or "")


def observation_from_messages(messages: list[Any]) -> Observation:
    obs = Observation()
    texts: list[str] = []
    calls: list[dict[str, Any]] = []
    steps = 0
    tokens = 0

    for message in messages or []:
        name = type(message).__name__
        if name in ("AIMessage", "AIMessageChunk"):
            steps += 1
            texts.append(_strip_thinking(_text_of(getattr(message, "content", ""))))
            for call in getattr(message, "tool_calls", None) or []:
                calls.append(
                    {
                        "name": str(call.get("name", "")),
                        "args": json.dumps(call.get("args") or {}, ensure_ascii=False),
                        "error": None,
                    }
                )
            usage = getattr(message, "usage_metadata", None) or {}
            tokens += int(usage.get("input_tokens") or 0) + int(
                usage.get("output_tokens") or 0
            )
        elif name == "ToolMessage":
            status = str(getattr(message, "status", "") or "")
            if status == "error" and calls:
                calls[-1]["error"] = _text_of(getattr(message, "content", ""))[:200] or "tool error"

    obs.final_text = "".join(texts)
    obs.tool_calls = calls
    obs.steps = steps
    obs.tokens = tokens
    return obs


class DeepAgentsSubmit:

    def __init__(self, model: str, *, timeout: float = 600.0) -> None:
        self._model = model
        self._timeout = timeout
        create, backend_cls, human = _import_deepagents()
        self._create_deep_agent = create
        self._FilesystemBackend = backend_cls
        self._HumanMessage = human

    async def __call__(self, task: Task, workspace: Path) -> Observation:
        backend = self._FilesystemBackend(root_dir=str(workspace), virtual_mode=True)
        agent = self._create_deep_agent(
            model=self._model, backend=backend, system_prompt=SYSTEM_PROMPT
        )
        started = time.monotonic()
        result = await asyncio.wait_for(
            agent.ainvoke({"messages": [self._HumanMessage(content=task.prompt)]}),
            timeout=self._timeout,
        )
        observation = observation_from_messages(
            list((result or {}).get("messages") or [])
        )
        observation.wall_ms = int((time.monotonic() - started) * 1000)
        return observation


async def run_suite(
    *, suite_path: Path, tier: str, model: str, out: Path, repeat: int = 1
) -> int:
    tasks = load_suite(suite_path)
    tasks = select_tasks(tasks, tier) if tier else tasks
    if not tasks:
        print(f"no tasks selected (suite={suite_path.name} tier={tier})", file=sys.stderr)
        return 1

    submit = DeepAgentsSubmit(model)
    root = out.parent / "deepagents-workspaces"
    root.mkdir(parents=True, exist_ok=True)
    runner = EvalRunner(submit, root)
    results = await runner.run_suite(tasks, repeat=repeat)

    report = build_report(
        suite=suite_path.stem, agent="deepagents", results=results, repeat=repeat
    )
    out.parent.mkdir(parents=True, exist_ok=True)
    out.write_text(
        json.dumps(report.to_dict(), ensure_ascii=False, indent=2), encoding="utf-8"
    )
    print(f"deepagents report written: {out}")
    print(f"  pass@k = {report.pass_at_k:.2%}  avg@k = {report.avg_at_k:.2%}")
    return 0


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(
        prog="evals-deepagents",
        description="E3：用同一批固件跑 vendor/deepagents，产出可与 Chiron 对照的报告",
    )
    parser.add_argument("--suite", default="full", help="固件名（不含 .json）")
    parser.add_argument("--tier", default="full", choices=["smoke", "full", ""])
    parser.add_argument("--model", required=True, help="传给 create_deep_agent 的模型名")
    parser.add_argument("--out", required=True, help="报告输出路径")
    parser.add_argument("--repeat", type=int, default=1)
    args = parser.parse_args(argv)

    suites_dir = Path(__file__).resolve().parent.parent / "suites"
    suite_path = suites_dir / f"{args.suite}.json"
    if not suite_path.is_file():
        raise SystemExit(f"suite not found: {suite_path}")

    return asyncio.run(
        run_suite(
            suite_path=suite_path,
            tier=args.tier,
            model=args.model,
            out=Path(args.out),
            repeat=args.repeat,
        )
    )


if __name__ == "__main__":
    sys.exit(main())
