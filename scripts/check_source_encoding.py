#!/usr/bin/env python3

from __future__ import annotations

import os
import pathlib
import subprocess
import sys


# Windows CI 的 Python 默认 stdout 是 cp1252，中文 print 会直接
# UnicodeEncodeError 把脚本打成失败（本地 UTF-8 终端下看不出来）。
# 这里显式切到 UTF-8；workflow 里的 PYTHONUTF8=1 是第二道保险。
if hasattr(sys.stdout, "reconfigure"):
    sys.stdout.reconfigure(encoding="utf-8", errors="replace")
if hasattr(sys.stderr, "reconfigure"):
    sys.stderr.reconfigure(encoding="utf-8", errors="replace")
REPLACEMENT = "\ufffd"

SKIP_PREFIXES = ("bundled/",)

BOM = b"\xef\xbb\xbf"


def tracked_files() -> list[str]:
    try:
        out = subprocess.run(
            ["git", "ls-files", "-z"],
            capture_output=True,
            check=True,
        ).stdout
    except FileNotFoundError:
        print("FATAL: 未找到 git —— 本检查依赖 git ls-files 枚举被跟踪文件", file=sys.stderr)
        raise SystemExit(2) from None
    except subprocess.CalledProcessError as exc:  # pragma: no cover - 仅环境异常
        print(f"FATAL: git ls-files 失败：{exc.stderr.decode('utf-8', 'replace')}", file=sys.stderr)
        raise SystemExit(2) from None
    return [os.fsdecode(name) for name in out.split(b"\x00") if name]


def check(path: str) -> list[str]:
    try:
        data = pathlib.Path(path).read_bytes()
    except OSError as exc:
        return [f"无法读取：{exc}"]

    if b"\x00" in data:
        return []

    if data.startswith(BOM):
        # 两类"脚本"需要 BOM 才能被各自的解释器正确读中文，其余一律禁止：
        #
        #   .ps1  PowerShell 5.1 按系统 ANSI 代码页读无 BOM 的 .ps1：中文注释/字符串
        #         会变乱码，甚至直接 parser error（实测：sync-assets.ps1 的 `throw`
        #         被判成非法 token）。
        #   .nsi  NSIS 3 只有在文件带 UTF-8 BOM 时才按 UTF-8 解析；`unicode true`
        #         的脚本里有中文（安装包界面文案），去掉 BOM 会变成乱码。
        #
        # 与 scripts/check_text_encoding.py 的 BOM_ALLOWED 保持一致——两套规则
        # 不一致的后果是：本地 pre-commit 过不了，而 CI 的 docs job 认为没问题。
        if path.lower().endswith((".ps1", ".nsi")):
            return []
        return [
            "文件以 UTF-8 BOM（U+FEFF）开头 —— 用**不带 BOM** 的 UTF-8 重写。"
            "BOM 会让 Dockerfile 的首个指令 / Makefile 的首行 / 严格解析器出问题"
            "（例外：.ps1 与 .nsi 必须带 BOM，见上）"
        ]

    try:
        text = data.decode("utf-8")
    except UnicodeDecodeError as exc:
        return [f"非法 UTF-8 字节：{exc}"]

    if REPLACEMENT not in text:
        return []

    return [f"第 {n} 行含 U+FFFD（字节已损坏）：{line.strip()[:100]}"
            for n, line in enumerate(text.splitlines(), 1)
            if REPLACEMENT in line]


def main() -> int:
    verbose = "--verbose" in sys.argv[1:]
    files = tracked_files()
    problems: list[tuple[str, str]] = []

    for path in files:
        if path.startswith(SKIP_PREFIXES):
            continue
        for issue in check(path):
            problems.append((path, issue))

    if problems:
        print("编码检查失败 —— 以下文件含 U+FFFD、非法 UTF-8 或 UTF-8 BOM，属**字节级问题**，不是排版问题：", file=sys.stderr)
        for path, issue in problems:
            print(f"  {path}: {issue}", file=sys.stderr)
        print("", file=sys.stderr)
        print("修复方式：用**不带 BOM** 的 UTF-8 重写该处文本（U+FFFD 无法自动还原）；"
              "若乱码出现在配置里，务必确认没有被它吞掉的条目。", file=sys.stderr)
        return 1

    if verbose:
        print(f"编码检查通过：{len(files)} 个被跟踪文件均为合法 UTF-8、不含 U+FFFD、且无 BOM")
    else:
        print("编码检查通过")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
