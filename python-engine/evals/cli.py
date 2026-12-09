from __future__ import annotations

import argparse
import asyncio
import json
import sys
from pathlib import Path
from typing import Any

from evals.firmware import Task, load_suite, select_tasks
from evals.report import SuiteReport, build_report, compare
from evals.runner import EvalRunner, SubmitFn

SUITES_DIR = Path(__file__).resolve().parent / "suites"


def _load_tasks(suite: str, tier: str | None) -> list[Task]:
    names = [s.strip() for s in str(suite).split(",") if s.strip()]
    if "full" in names and "smoke" not in names:
        names.insert(0, "smoke")

    tasks: list[Task] = []
    seen: set[str] = set()
    for name in names:
        path = SUITES_DIR / f"{name}.json"
        if not path.is_file():
            raise SystemExit(f"suite not found: {path}")
        for task in load_suite(path):
            if task.id in seen:
                raise SystemExit(f"duplicate task id across suites: {task.id!r}")
            seen.add(task.id)
            tasks.append(task)
    return select_tasks(tasks, tier) if tier else tasks


def _load_scripted(suite: str) -> dict[str, dict[str, Any]]:
    scripts: dict[str, dict[str, Any]] = {}
    for name in [s.strip() for s in str(suite).split(",") if s.strip()]:
        path = SUITES_DIR / f"{name}.scripted.json"
        if not path.is_file():
            continue
        payload = json.loads(path.read_text(encoding="utf-8"))
        scripts.update(
            {str(k): dict(v) for k, v in payload.items() if isinstance(v, dict)}
        )
    return scripts


def _build_submit(args: argparse.Namespace) -> SubmitFn:
    if args.submit == "http":
        from evals.submit import HttpSubmit

        if not args.base_url:
            raise SystemExit("--base-url is required with --submit http")
        return HttpSubmit(args.base_url, args.api_key or "")
    from evals.submit import ScriptedSubmit

    return ScriptedSubmit(_load_scripted(args.suite))


def _print_summary(report: SuiteReport) -> None:
    print(f"suite={report.suite} agent={report.agent} repeat={report.repeat}")
    print(f"  pass@k = {report.pass_at_k:.2%}   avg@k = {report.avg_at_k:.2%}")
    print("  by category:")
    for category, row in report.by_category().items():
        print(
            f"    {category:<10} pass@k={row['pass_at_k']:.2%} "
            f"avg@k={row['avg_at_k']:.2%} avg_steps={row['avg_steps']:.1f}"
        )
    failed = [t for t in report.tasks if not t.ever_passed]
    if failed:
        print("  failures:")
        for task in failed:
            print(f"    - {task.task_id}")
            for detail in task.failures[:3]:
                print(f"        {detail}")


async def _cmd_run(args: argparse.Namespace) -> int:
    tasks = _load_tasks(args.suite, args.tier)
    if not tasks:
        print(f"no tasks selected (suite={args.suite} tier={args.tier})", file=sys.stderr)
        return 1

    submit = _build_submit(args)
    root = Path(args.workdir or "out/eval-workspaces")
    root.mkdir(parents=True, exist_ok=True)
    runner = EvalRunner(submit, root, keep_workspaces=args.keep_workspaces)
    results = await runner.run_suite(tasks, repeat=args.repeat)

    report = build_report(
        suite=args.suite, agent=args.agent, results=results, repeat=args.repeat
    )
    _print_summary(report)

    if args.report:
        out = Path(args.report)
        out.parent.mkdir(parents=True, exist_ok=True)
        out.write_text(
            json.dumps(report.to_dict(), ensure_ascii=False, indent=2), encoding="utf-8"
        )
        print(f"report written: {out}")

    return 0 if report.pass_at_k == 1.0 else 1


def _cmd_compare(args: argparse.Namespace) -> int:
    reports: dict[str, SuiteReport] = {}
    for raw_path in args.reports:
        payload = json.loads(Path(raw_path).read_text(encoding="utf-8"))
        reports[str(payload.get("agent", raw_path))] = _report_from_dict(payload)
    table = compare(reports)
    print(json.dumps(table, ensure_ascii=False, indent=2))
    return 0


def _report_from_dict(payload: dict[str, Any]) -> SuiteReport:
    from evals.report import TaskSummary

    tasks = [
        TaskSummary(
            task_id=str(t.get("task_id", "")),
            category=str(t.get("category", "")),
            attempts=int(t.get("attempts", 1)),
            passes=int(t.get("passes", 0)),
            avg_steps=float(t.get("avg_steps", 0.0)),
            avg_tool_calls=float(t.get("avg_tool_calls", 0.0)),
            avg_tokens=float(t.get("avg_tokens", 0.0)),
            avg_wall_ms=float(t.get("avg_wall_ms", 0.0)),
            failures=[str(f) for f in (t.get("failures") or [])],
        )
        for t in (payload.get("tasks") or [])
    ]
    return SuiteReport(
        suite=str(payload.get("suite", "")),
        agent=str(payload.get("agent", "")),
        tasks=tasks,
        repeat=int(payload.get("repeat", 1)),
    )


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(prog="evals", description="Chiron 评测套件")
    sub = parser.add_subparsers(dest="command", required=True)

    run = sub.add_parser("run", help="跑一个套件")
    run.add_argument("--suite", required=True)
    run.add_argument("--agent", default="chiron")
    run.add_argument("--tier", choices=["smoke", "full"], default=None)
    run.add_argument("--submit", choices=["scripted", "http"], default="scripted")
    run.add_argument("--base-url", default="")
    run.add_argument("--api-key", default="")
    run.add_argument("--repeat", type=int, default=1, help="每条任务跑几次（pass@k）")
    run.add_argument("--report", default="")
    run.add_argument("--workdir", default="")
    run.add_argument("--keep-workspaces", action="store_true")

    cmp_cmd = sub.add_parser("compare", help="对照多份报告")
    cmp_cmd.add_argument("reports", nargs="+")

    args = parser.parse_args(argv)
    if args.command == "run":
        return asyncio.run(_cmd_run(args))
    return _cmd_compare(args)


if __name__ == "__main__":
    sys.exit(main())
