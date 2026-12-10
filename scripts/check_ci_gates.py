#!/usr/bin/env python3

from __future__ import annotations

import sys

import re
from pathlib import Path


# Windows CI 的 Python 默认 stdout 是 cp1252，中文 print 会 UnicodeEncodeError。
if hasattr(sys.stdout, "reconfigure"):
    sys.stdout.reconfigure(encoding="utf-8", errors="replace")
if hasattr(sys.stderr, "reconfigure"):
    sys.stderr.reconfigure(encoding="utf-8", errors="replace")
ROOT = Path(__file__).resolve().parents[1]
CI = ROOT / ".github" / "workflows" / "ci.yml"
GO_VERSION = ROOT / ".go-version"

GATES: list[tuple[str, str]] = [
    ("Go 版本从 .go-version 取（不跟 go.mod 的次要版本漂移）", r"go-version-file:\s*\.go-version"),
    ("gofmt 门禁（干净才通过）", r"gofmt -l"),
    ("golangci-lint（版本显式固定）", r"GOLANGCI_LINT_VERSION:\s*v?\d+\.\d+\.\d+"),
    ("govulncheck（版本显式固定）", r"GOVULNCHECK_VERSION:\s*v?\d+\.\d+\.\d+"),
    ("go test -race（并发重的包）", r"go test[^\n]*-race"),
    ("单元测试跳过 Live/Diag 的口径", r"-skip 'Live\|Diag'"),
    ("跨 OS job（Windows）", r"runs-on:\s*windows-latest"),
    ("沙箱隔离用例不许静默 skip", r"-qE '\^\[0-9\]\+ skipped'"),
    ("文档断链检查", r"run:\s*python scripts/check_doc_links\.py"),
    ("Markdown 表格结构检查", r"run:\s*python scripts/check_md_tables\.py"),
    ("pip-audit（版本显式固定）", r"pip-audit==\d+\.\d+\.\d+"),
    ("SBOM 工具（syft，版本显式固定）", r"anchore/syft/main/install\.sh[\s\S]{0,120}v\d+\.\d+\.\d+"),
    ("SBOM / 审计报告归档", r"supply-chain-reports"),
    ("镜像扫描（可修复 CRITICAL 阻塞）", r"--severity CRITICAL --exit-code 1"),
    ("门禁自检自身被 CI 调用", r"run:\s*python scripts/check_ci_gates\.py"),
]

JOBS: list[str] = ["pageindex", "sandbox-service", "supply-chain"]


def strip_comments(text: str) -> str:
    return "\n".join("" if line.lstrip().startswith("#") else line for line in text.splitlines())


def jobs_section(text: str) -> str:
    start = re.search(r"^jobs:[ \t]*$", text, re.MULTILINE)
    if start is None:
        return ""
    rest = text[start.end():]
    end = re.search(r"^\S", rest, re.MULTILINE)
    return rest[:end.start()] if end else rest


def job_ids(text: str) -> set[str]:
    return set(re.findall(r"""^ {2}["']?([A-Za-z0-9_-]+)["']?:[ \t]*$""", jobs_section(text), re.MULTILINE))


def main() -> int:
    problems: list[str] = []

    if not CI.is_file():
        print(f"[FAIL] 缺少 {CI.relative_to(ROOT)}")
        return 1
    text = strip_comments(CI.read_text(encoding="utf-8"))

    if not GO_VERSION.is_file():
        problems.append(".go-version 不存在（Go 门禁没有固定版本可依）")
    else:
        version = GO_VERSION.read_text(encoding="utf-8").strip()
        if not re.fullmatch(r"1\.\d+\.\d+", version):
            problems.append(f".go-version 内容不是补丁级版本：{version!r}")

    jobs = job_ids(text)
    if not jobs:
        problems.append("jobs: 段解析不到任何 job —— 判据失效（workflow 结构或 job 缩进变了？）")
    for job in JOBS:
        if job in jobs:
            print(f"[ OK ] 独立 job：{job}")
        else:
            problems.append(f"缺少独立 job：{job}（jobs: 段里没有这个键）")

    for label, pattern in GATES:
        if re.search(pattern, text, re.MULTILINE):
            print(f"[ OK ] {label}")
        else:
            problems.append(f"缺少门禁：{label}（正则 {pattern}）")

    if problems:
        print()
        for p in problems:
            print(f"[FAIL] {p}")
        return 1
    print(f"\n全部 {len(GATES) + len(JOBS)} 条 CI 门禁存在。")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
