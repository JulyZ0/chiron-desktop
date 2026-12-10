"""盘点所有仍指向 python-engine 的引用（P7-5 删除前的证据收集）。

用法：
    python scripts/inventory_python_engine_refs.py            # 打印分类清单
    python scripts/inventory_python_engine_refs.py --check    # 运行时关键类非空则退出码 1

设计意图：删除 python-engine 是不可逆动作，先要有一份**可复现**的清单，
并按"是否运行时关键"分类。反复跑这个脚本就能看到删除进度，
而不是靠记忆判断"还有没有依赖"。
"""

from __future__ import annotations

import argparse
import os
import re
import sys
from pathlib import Path


# Windows CI 的 Python 默认 stdout 是 cp1252，中文 print 会直接
# UnicodeEncodeError 把脚本打成失败（本地 UTF-8 终端下看不出来）。
# 这里显式切到 UTF-8；workflow 里的 PYTHONUTF8=1 是第二道保险。
if hasattr(sys.stdout, "reconfigure"):
    sys.stdout.reconfigure(encoding="utf-8", errors="replace")
if hasattr(sys.stderr, "reconfigure"):
    sys.stderr.reconfigure(encoding="utf-8", errors="replace")
ROOT = Path(__file__).resolve().parent.parent

PATTERN = re.compile(r"python-engine|python_engine|pythonEngine|PYTHON_ENGINE")

# 扫描范围：只扫会进产物或参与运行的文件（跳过 node_modules/临时目录/日志）
SCAN_SUFFIXES = {".go", ".nsi", ".ps1", ".py", ".yml", ".yaml", ".md", ".json", ".vue", ".ts"}
SKIP_DIRS = {
    "node_modules", ".git", "tmp", "logs", "dist", "bundled", ".pytest_cache",
    "__pycache__", "python-engine", "venv", ".venv", "resources", "licenses",
    "market", "assets",
}

COMMENT_PREFIXES = ("//", "#", "*", "/*", "<!--", "--", "'")


def is_comment_line(line: str) -> bool:
    """判断一行是否只是注释。

    **这一条很要紧**：很多文件的命中其实是"对应 python-engine/app/api/deps.py"
    这类出处注释，代码早已本地实现。把它们算成运行时依赖会让门槛永远过不去，
    也会把真正要清的东西淹没在噪声里。
    """
    stripped = line.strip()
    if not stripped:
        return True
    return stripped.startswith(COMMENT_PREFIXES)


# 分类规则：判定函数接收相对路径，返回该文件属于哪些类别。
def classify(rel: str) -> list[str]:
    out: list[str] = []
    # **测试文件只归 tests**：它们不进产物，也不算运行时依赖。
    # 否则"给监控加一条组件名断言"就会让关键类数字上涨，门槛失去意义。
    if rel.endswith("_test.go"):
        return ["tests"]
    if rel.startswith("cmd/chiron-desktop/build/") or rel.startswith("cmd/chiron-desktop/scripts/"):
        out.append("packaging")
    if rel.startswith("internal/shell/") or rel.startswith("cmd/chiron-desktop/"):
        out.append("runtime-launch")
    if rel.startswith("internal/api/"):
        out.append("http-forwarding")
    if rel.startswith("docs/"):
        out.append("docs")
    if rel.startswith("scripts/"):
        out.append("dev-scripts")
    if rel.startswith("desktop-local/") or rel.startswith("config/"):
        out.append("dev-runtime")
    if not out:
        out.append("other")
    return out


# 运行时关键类别：这些清空才可能真正"不再依赖 Python"
CRITICAL = ("runtime-launch", "packaging", "http-forwarding")


def scan() -> dict[str, list[tuple[str, int, list[str]]]]:
    """返回 类别 → [(相对路径, 命中数, 命中行)]。"""
    buckets: dict[str, list[tuple[str, int, list[str]]]] = {}
    for path in ROOT.rglob("*"):
        if not path.is_file():
            continue
        if path.suffix.lower() not in SCAN_SUFFIXES:
            continue
        parts = set(path.relative_to(ROOT).parts)
        if parts & SKIP_DIRS:
            continue
        try:
            text = path.read_text(encoding="utf-8", errors="ignore")
        except OSError:
            continue
        lines = [line.strip() for line in text.splitlines() if PATTERN.search(line)]
        if not lines:
            continue
        code_lines = [line for line in lines if not is_comment_line(line)]
        rel = path.relative_to(ROOT).as_posix()
        if code_lines:
            buckets.setdefault("_all", []).append((rel, len(code_lines), code_lines))
        else:
            buckets.setdefault("_comments", []).append((rel, len(lines), lines))
    # 再按文件分类展开
    result: dict[str, list[tuple[str, int, list[str]]]] = {}
    for rel, count, lines in buckets.get("_all", []):
        for category in classify(rel):
            result.setdefault(category, []).append((rel, count, lines))
    # 只有注释命中的文件单独归一类：不算运行时依赖。
    if buckets.get("_comments"):
        result["comments-only"] = buckets["_comments"]
    return result


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--check", action="store_true", help="运行时关键类非空则退出码 1")
    parser.add_argument("--verbose", "-v", action="store_true", help="打印命中行")
    args = parser.parse_args(argv)

    buckets = scan()
    if not buckets:
        print("OK: 没有发现 python-engine 引用")
        return 0

    print("python-engine 引用清单（按类别）：")
    for category in sorted(buckets):
        entries = sorted(buckets[category])
        total = sum(count for _, count, _ in entries)
        print(f"\n[{category}] {len(entries)} 个文件 / {total} 处")
        for rel, count, lines in entries:
            marker = " *" if category in CRITICAL else "  "
            print(f"{marker} {rel} ({count})")
            if args.verbose:
                for line in lines[:5]:
                    print(f"      {line[:120]}")

    critical_entries = sum(
        len(buckets.get(category, [])) for category in CRITICAL
    )
    print(f"\n运行时关键类（{', '.join(CRITICAL)}）文件数：{critical_entries}")

    # **门槛的语义随迁移阶段变化**（这一点必须写清楚）：
    #
    #   删除前：python-engine 目录还在，"残留引用"意味着删不干净 → 必须为 0
    #   删除后：目录已不存在，剩下的关键类命中都是**有意保留**的东西——
    #           `PYTHON_ENGINE_ADDRESS` 环境变量名（对外契约）、
    #           打包排除名单里的字符串（自检用）、
    #           监控文案（引擎已退场但探活结构保留）
    #           此时要求 0 等于要求"删掉对外契约"，是错的。
    #
    # 所以门槛只在"目录仍存在"时生效；目录不在时脚本退化为**报告**工具，
    # 避免在 CI 里造成永久红灯（永久红灯会掩盖真正的漂移）。
    # 注意判"有内容"而不是"目录存在"：删除后可能留下一个被进程当工作目录锁住的
    # **空** python-engine/（rmdir 要等进程退出）。空目录不代表引擎还在。
    engine_dir = ROOT / "python-engine"
    engine_present = engine_dir.is_dir() and any(engine_dir.iterdir())
    if args.check:
        if not engine_present:
            print("OK: python-engine 已删除，门槛关闭（本脚本作为报告使用）")
            return 0
        if critical_entries:
            print("FAIL: 仍有运行时关键引用，不能删除 python-engine")
            return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
