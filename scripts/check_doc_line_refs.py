#!/usr/bin/env python

from __future__ import annotations

import pathlib
import re
import sys


# Windows CI 的 Python 默认 stdout 是 cp1252，中文 print 会直接
# UnicodeEncodeError 把脚本打成失败（本地 UTF-8 终端下看不出来）。
# 这里显式切到 UTF-8；workflow 里的 PYTHONUTF8=1 是第二道保险。
if hasattr(sys.stdout, "reconfigure"):
    sys.stdout.reconfigure(encoding="utf-8", errors="replace")
if hasattr(sys.stderr, "reconfigure"):
    sys.stderr.reconfigure(encoding="utf-8", errors="replace")
ROOT = pathlib.Path(__file__).resolve().parent.parent

PAT = re.compile(r"([A-Za-z0-9_./\-]+\.(?:ts|vue|py|go|md|mjs|json|yml|yaml|css|jinja2)):(\d+)(?:-(\d+))?")

HIST = re.compile(r"(原记|此前记|复测|再测|原为|曾记)")

PREFIXES = ["", "frontend-vue/src/", "frontend-vue/", "python-engine/", "internal/", "docs/"]


def resolve(path_text: str) -> pathlib.Path | None:
    for pre in PREFIXES:
        cand = ROOT / (pre + path_text)
        if cand.is_file():
            return cand
    name = pathlib.PurePosixPath(path_text).name
    hits = [
        p for p in ROOT.rglob(name)
        if p.is_file() and "node_modules" not in str(p) and ".pnpm-store" not in str(p)
    ]
    return hits[0] if len(hits) == 1 else None


def main() -> int:
    show_all = "--all" in sys.argv

    candidates: dict[tuple[str, int, int | None], list[str]] = {}
    docs = list((ROOT / "docs").glob("*.md"))

    for f in docs:
        for i, line in enumerate(f.read_text(encoding="utf-8").splitlines(), 1):
            if HIST.search(line):
                continue
            for m in PAT.finditer(line):
                path, start, end = m.group(1), int(m.group(2)), m.group(3)
                candidates.setdefault((path, start, int(end) if end else None), []).append(f"{f.name}:{i}")

    over: list[tuple[str, int, int | None, int, pathlib.Path, list[str]]] = []
    unresolved: list[tuple[str, int, list[str]]] = []
    for (path, start, end), refs in sorted(
        candidates.items(), key=lambda item: (item[0][0], item[0][1], item[0][2] or 0)
    ):
        real = resolve(path)
        if real is None:
            unresolved.append((path, start, refs))
            continue
        total = len(real.read_text(encoding="utf-8", errors="replace").splitlines())
        if max(start, end or 0) > total:
            over.append((path, start, end, total, real.relative_to(ROOT), refs))

    print(f"抽到 {len(candidates)} 条 (路径, 行号) 断言（已跳过带日期的历史引用）")
    print(f"路径解析不了：{len(unresolved)} 条（简写/聚合引用，跳过）")
    print(f"**行号超出文件长度：{len(over)} 条**")
    for path, start, end, total, real, refs in over:
        span = f"{start}" if end is None else f"{start}-{end}"
        print(f"  [X] {path}:{span} → {real} 实际只有 {total} 行   ← 引用自 {', '.join(refs[:3])}")

    if show_all and unresolved:
        print("\n解析不到的（--all）：")
        for path, start, refs in unresolved:
            print(f"  ? {path}:{start}   ← 引用自 {', '.join(refs[:2])}")

    print("\n（复核工具：只报「超出文件长度」这种零假阳性的硬错误；改完请重跑）")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
