#!/usr/bin/env python

from __future__ import annotations

import argparse
import json
import os
import shutil
import subprocess
import sys
import time
import uuid


# Windows CI 的 Python 默认 stdout 是 cp1252，中文 print 会直接
# UnicodeEncodeError 把脚本打成失败（本地 UTF-8 终端下看不出来）。
# 这里显式切到 UTF-8；workflow 里的 PYTHONUTF8=1 是第二道保险。
if hasattr(sys.stdout, "reconfigure"):
    sys.stdout.reconfigure(encoding="utf-8", errors="replace")
if hasattr(sys.stderr, "reconfigure"):
    sys.stderr.reconfigure(encoding="utf-8", errors="replace")
DEFAULT_READ_P95_MS = 50.0
DEFAULT_WRITE_P95_MS = 150.0


def _write(path: str, data: bytes) -> None:
    with open(path, "wb") as fh:
        fh.write(data)


def _read(path: str) -> bytes:
    with open(path, "rb") as fh:
        return fh.read()


def percentile(values: list[float], p: float) -> float:
    if not values:
        return 0.0
    ordered = sorted(values)
    idx = min(len(ordered) - 1, max(0, int(round(p / 100 * (len(ordered) - 1)))))
    return ordered[idx]


def timed(fn) -> tuple[float, object]:
    start = time.perf_counter()
    result = fn()
    return (time.perf_counter() - start) * 1000.0, result


def _metric(values: list[float]) -> dict:
    return {
        "p50_ms": round(percentile(values, 50), 3),
        "p95_ms": round(percentile(values, 95), 3),
        "samples": len(values),
    }


def _git_probe(root: str, timeout: float = 30.0) -> dict:
    start = time.perf_counter()
    result = {"available": False, "ms": None, "error": ""}
    try:
        proc = subprocess.run(
            ["git", "-C", root, "rev-parse", "--is-inside-work-tree"],
            capture_output=True,
            timeout=timeout,
            text=True,
        )
        result["ms"] = round((time.perf_counter() - start) * 1000.0, 3)
        result["available"] = proc.returncode == 0 and proc.stdout.strip() == "true"
        if not result["available"]:
            detail = (proc.stderr or proc.stdout).strip().splitlines()
            result["error"] = detail[0][:200] if detail else f"git exit={proc.returncode}"
    except Exception as exc:  # noqa: BLE001 - 缺 git / 超时都按不可用上报
        result["ms"] = round((time.perf_counter() - start) * 1000.0, 3)
        result["error"] = f"{type(exc).__name__}: {exc}"
    return result


def run_bench(
    root: str,
    *,
    files: int = 50,
    size_kb: int = 64,
    rounds: int = 10,
    skip_git: bool = False,
    git_timeout: float = 30.0,
) -> dict:
    root = os.path.abspath(root)
    if not os.path.isdir(root):
        return {
            "root": root,
            "error": f"挂载点不存在或不是目录: {root}",
            "errors": [f"挂载点不存在或不是目录: {root}"],
            "read": _metric([]),
            "write": _metric([]),
            "list": _metric([]),
            "rename": _metric([]),
            "delete": _metric([]),
            "git": {"available": None, "ms": None, "error": "", "skipped": skip_git},
        }

    payload = (b"chiron-bench\n" * max(1, size_kb * 1024 // 13))[: size_kb * 1024]
    bench_dir = os.path.join(root, f".chiron-bench-{uuid.uuid4().hex[:8]}")
    read_ms: list[float] = []
    write_ms: list[float] = []
    rename_ms: list[float] = []
    delete_ms: list[float] = []
    list_ms: list[float] = []
    errors: list[str] = []
    files_paths: list[str] = []

    try:
        os.makedirs(bench_dir, exist_ok=False)
        for i in range(max(1, files)):
            path = os.path.join(bench_dir, f"f{i}.bin")
            elapsed, _ = timed(lambda p=path: _write(p, payload))
            write_ms.append(elapsed)
            files_paths.append(path)

        for _ in range(max(1, rounds)):
            elapsed, _ = timed(lambda: len(os.listdir(bench_dir)))
            list_ms.append(elapsed)
            for path in files_paths[: min(20, len(files_paths))]:
                elapsed, _ = timed(lambda p=path: _read(p))
                read_ms.append(elapsed)

        for i, path in enumerate(files_paths[: min(20, len(files_paths))]):
            new_path = path + ".renamed"
            elapsed, _ = timed(lambda a=path, b=new_path: os.replace(a, b))
            rename_ms.append(elapsed)
            files_paths[i] = new_path

        for path in files_paths:
            elapsed, _ = timed(lambda p=path: os.remove(p))
            delete_ms.append(elapsed)
    except Exception as exc:  # noqa: BLE001 - 基准失败也要输出已采集部分
        errors.append(f"{type(exc).__name__}: {exc}")
    finally:
        shutil.rmtree(bench_dir, ignore_errors=True)

    if skip_git:
        git = {"available": None, "ms": None, "error": "", "skipped": True}
    else:
        git = {"skipped": False, **_git_probe(root, timeout=git_timeout)}

    return {
        "root": root,
        "files": files,
        "size_kb": size_kb,
        "rounds": rounds,
        "read": _metric(read_ms),
        "write": _metric(write_ms),
        "list": _metric(list_ms),
        "rename": _metric(rename_ms),
        "delete": _metric(delete_ms),
        "git": git,
        "errors": errors,
    }


def evaluate(
    report: dict,
    *,
    read_p95_ms: float = DEFAULT_READ_P95_MS,
    write_p95_ms: float = DEFAULT_WRITE_P95_MS,
) -> dict:
    reasons: list[str] = []
    read = report.get("read") or {}
    write = report.get("write") or {}
    git = report.get("git") or {}

    if report.get("error"):
        reasons.append(str(report["error"]))
    if report.get("errors"):
        reasons.extend(f"I/O 错误: {e}" for e in report["errors"])
    if not read.get("samples"):
        reasons.append("没有读到任何样本（挂载点不可读？）")
    elif float(read.get("p95_ms") or 0) > read_p95_ms:
        reasons.append(f"读 P95 {read['p95_ms']}ms > 门限 {read_p95_ms}ms")
    if not write.get("samples"):
        reasons.append("没有写入任何样本（挂载点不可写？）")
    elif float(write.get("p95_ms") or 0) > write_p95_ms:
        reasons.append(f"写 P95 {write['p95_ms']}ms > 门限 {write_p95_ms}ms")
    if not git.get("skipped") and git.get("available") is not True:
        reasons.append("git 不可用（挂载目录不是可识别的工作树）" + (f"：{git['error']}" if git.get("error") else ""))

    return {
        "passed": not reasons,
        "reasons": reasons,
        "thresholds": {"read_p95_ms": read_p95_ms, "write_p95_ms": write_p95_ms},
    }


def format_summary(report: dict, verdict: dict) -> str:
    lines = [
        f"R2 基准目录：{report.get('root', '')}",
        f"  读   P50 {report['read']['p50_ms']}ms  P95 {report['read']['p95_ms']}ms "
        f"（门限 {verdict['thresholds']['read_p95_ms']}ms，{report['read']['samples']} 样本）",
        f"  写   P50 {report['write']['p50_ms']}ms  P95 {report['write']['p95_ms']}ms "
        f"（门限 {verdict['thresholds']['write_p95_ms']}ms，{report['write']['samples']} 样本）",
        f"  rename P95 {report['rename']['p95_ms']}ms  delete P95 {report['delete']['p95_ms']}ms",
    ]
    git = report.get("git") or {}
    if git.get("skipped"):
        lines.append("  git  已跳过（--skip-git，验收门禁不给结论）")
    else:
        lines.append(f"  git  {'可用' if git.get('available') else '不可用'}  {git.get('ms') or '-'}ms")
    if verdict["passed"]:
        lines.append("R2 I/O + git 决策门：通过")
    else:
        lines.append("R2 I/O + git 决策门：未通过")
        lines.extend(f"  - {r}" for r in verdict["reasons"])
    lines.append("仍待真实主机确认：fs/git/run_code 全链路联调、rename/delete 业务侧生效、10 分钟稳定性。")
    return "\n".join(lines)


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--root", required=True, help="rclone 挂载点（client 项目根）")
    parser.add_argument("--files", type=int, default=50)
    parser.add_argument("--size-kb", type=int, default=64)
    parser.add_argument("--rounds", type=int, default=10)
    parser.add_argument("--read-p95-ms", type=float, default=DEFAULT_READ_P95_MS)
    parser.add_argument("--write-p95-ms", type=float, default=DEFAULT_WRITE_P95_MS)
    parser.add_argument("--skip-git", action="store_true")
    parser.add_argument("--json-out", default="", help="把报告写到文件（仍会打印到 stdout）")
    args = parser.parse_args()

    root = os.path.abspath(args.root)
    if not os.path.isdir(root):
        print(f"挂载点不存在或不是目录: {root}", file=sys.stderr)
        return 2

    report = run_bench(
        root,
        files=args.files,
        size_kb=args.size_kb,
        rounds=args.rounds,
        skip_git=args.skip_git,
    )
    verdict = evaluate(report, read_p95_ms=args.read_p95_ms, write_p95_ms=args.write_p95_ms)
    report["thresholds"] = verdict["thresholds"]
    report["verdict"] = verdict
    print(json.dumps(report, ensure_ascii=False, indent=2))
    print(format_summary(report, verdict))
    if args.json_out:
        with open(args.json_out, "w", encoding="utf-8") as fh:
            json.dump(report, fh, ensure_ascii=False, indent=2)
    return 0 if verdict["passed"] else 1


if __name__ == "__main__":
    raise SystemExit(main())
