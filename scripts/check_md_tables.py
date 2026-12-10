from __future__ import annotations

import pathlib
import re
import subprocess
import sys


# Windows CI 的 Python 默认 stdout 是 cp1252，中文 print 会直接
# UnicodeEncodeError 把脚本打成失败（本地 UTF-8 终端下看不出来）。
# 这里显式切到 UTF-8；workflow 里的 PYTHONUTF8=1 是第二道保险。
if hasattr(sys.stdout, "reconfigure"):
    sys.stdout.reconfigure(encoding="utf-8", errors="replace")
if hasattr(sys.stderr, "reconfigure"):
    sys.stderr.reconfigure(encoding="utf-8", errors="replace")
REPO = pathlib.Path(__file__).resolve().parent.parent
BASELINE = REPO / "scripts" / "md_tables_baseline.txt"
SKIP_PREFIXES = ("vendor/", "node_modules/", "frontend-vue/dist/", "bundled/")
UNESCAPED_PIPE = re.compile(r"(?<!\\)\|")


def tracked_markdown() -> list[str]:
    out = subprocess.run(
        ["git", "ls-files", "*.md"], cwd=REPO, capture_output=True, text=True, check=True
    ).stdout
    return [
        line.strip()
        for line in out.splitlines()
        if line.strip() and not line.strip().startswith(SKIP_PREFIXES)
    ]


def bad_blocks(text: str) -> list[tuple[int, int, int]]:
    out: list[tuple[int, int, int]] = []
    start: int | None = None
    expected = 0
    for lineno, line in enumerate(text.splitlines(), start=1):
        if line.startswith("|"):
            count = len(UNESCAPED_PIPE.findall(line))
            if start is None:
                start, expected = lineno, count
            elif count != expected:
                out.append((start, expected, count))
                start, expected = None, 0
        else:
            start, expected = None, 0
    return out


def load_baseline() -> dict[str, int]:
    if not BASELINE.exists():
        return {}
    out: dict[str, int] = {}
    for line in BASELINE.read_text(encoding="utf-8").splitlines():
        line = line.strip()
        if not line or line.startswith("#"):
            continue
        path, _, count = line.partition("\t")
        out[path] = int(count or 0)
    return out


def write_baseline(current: dict[str, int]) -> None:
    lines = [
        "# Markdown 表格结构基线（存量债务）：这些 .md 里存在列数不一致的表格块。",
        "# 由 `python scripts/check_md_tables.py --write-baseline` 生成；**只应缩小**。",
        "# 每清掉一个块就下调对应数字；新增不一致会被守卫直接判失败（不要往这里加）。",
        "# 格式：<仓库相对路径>\\t<允许的不一致块数>",
        "",
    ]
    lines += [f"{path}\t{count}" for path, count in sorted(current.items())]
    BASELINE.write_text("\n".join(lines) + "\n", encoding="utf-8")
    print(f"已写入基线：{len(current)} 个文件 → {BASELINE.relative_to(REPO)}")


def main() -> int:
    found: dict[str, list[tuple[int, int, int]]] = {}
    checked = 0
    for rel in tracked_markdown():
        path = REPO / rel
        try:
            text = path.read_text(encoding="utf-8")
        except (UnicodeDecodeError, OSError):
            continue
        checked += 1
        hits = bad_blocks(text)
        if hits:
            found[rel] = hits

    if "--write-baseline" in sys.argv:
        write_baseline({rel: len(hits) for rel, hits in found.items()})
        return 0

    if "--list" in sys.argv:
        for rel in sorted(found):
            for start, expected, actual in found[rel]:
                print(f"{rel}:{start}  期望 {expected} 个 | ，实际 {actual}")
        print(f"检查了 {checked} 个 .md；不一致块 {sum(len(v) for v in found.values())} 个")
        return 0

    known = load_baseline()
    current = {rel: len(hits) for rel, hits in found.items()}
    new = {rel: n for rel, n in current.items() if n > known.get(rel, 0)}
    resolved = sorted(rel for rel in known if current.get(rel, 0) < known[rel])

    print(f"检查了 {checked} 个 .md；存量基线 {len(known)} 个文件")
    if resolved:
        print(f"提示：这些文件的存量已下降或清零，可下调/删除基线：{resolved}")
    if new:
        print("\nFAIL: 以下 .md 的表格列数不一致（**新增**）：")
        for rel in sorted(new):
            for start, expected, actual in found[rel]:
                print(f"  {rel}:{start}  期望 {expected} 个 | ，实际 {actual}")
        print("\n修好它，或（确实要接受新债务时）跑 --write-baseline。")
        return 1
    if known:
        print(
            f"OK: 无新增表格结构问题（已知 {sum(known.values())} 个块，"
            f"见 {BASELINE.relative_to(REPO)}）"
        )
    else:
        print("OK: 无新增表格结构问题（存量基线为空 —— 新增即失败）")
    return 0


if __name__ == "__main__":
    sys.exit(main())
