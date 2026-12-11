#!/usr/bin/env python3
"""校验 `runtimes/index.json` 的完整性。

为什么单独成脚本：这段逻辑原来内联在 release.yml 的 PowerShell 里，
本地没法跑、也就没法验证。而它是**发布前的最后一道闸**——客户端会强制校验
sha256 与 size，清单里缺一个字段就等于那一条装不上。

检查项：
  schema 是 1
  每条都有 kind/version/url或file/sha256(64 位)/size_bytes>0/entry
  file 字段不与 base_url 冲突（file 存在时 base_url 必须能让它拼成绝对地址）
  kind 合法；组件（有 name）的 kind 也合法
"""

from __future__ import annotations

import json
import sys

# Windows CI 的 Python 默认 stdout 是 cp1252，中文 print 会 UnicodeEncodeError。
if hasattr(sys.stdout, "reconfigure"):
    sys.stdout.reconfigure(encoding="utf-8", errors="replace")
if hasattr(sys.stderr, "reconfigure"):
    sys.stderr.reconfigure(encoding="utf-8", errors="replace")

VALID_KINDS = {"python", "node", "jdk", "uv"}
SCHEMA = 1


def check(index: dict) -> list[str]:
    problems: list[str] = []

    if index.get("schema") != SCHEMA:
        problems.append(f"schema 应为 {SCHEMA}，实际 {index.get('schema')}")

    runtimes = index.get("runtimes")
    if not isinstance(runtimes, list) or not runtimes:
        problems.append("runtimes 为空或不是数组")
        return problems

    base_url = str(index.get("base_url") or "").strip()
    seen: set[tuple[str, str, str]] = set()

    for position, item in enumerate(runtimes, 1):
        if not isinstance(item, dict):
            problems.append(f"第 {position} 条不是对象")
            continue

        kind = str(item.get("kind") or "")
        version = str(item.get("version") or "")
        name = str(item.get("name") or "")
        label = f"{name or kind} {version}".strip() or f"第 {position} 条"

        if kind not in VALID_KINDS:
            problems.append(f"{label}: kind 非法（{kind!r}）")
        if not version:
            problems.append(f"{label}: 缺 version")
        if not str(item.get("entry") or "").strip():
            problems.append(f"{label}: 缺 entry（客户端不知道执行哪个文件）")

        sha = str(item.get("sha256") or "")
        if len(sha) != 64:
            problems.append(f"{label}: sha256 必须是 64 位（实际 {len(sha)} 位）")
        elif any(ch not in "0123456789abcdefABCDEF" for ch in sha):
            problems.append(f"{label}: sha256 含非十六进制字符")

        size = item.get("size_bytes")
        if not isinstance(size, int) or size <= 0:
            problems.append(f"{label}: size_bytes 必须是正整数（实际 {size!r}）")

        url = str(item.get("url") or "").strip()
        file = str(item.get("file") or "").strip()
        if not url and not file:
            problems.append(f"{label}: url 与 file 至少要有其一")
        if file and not base_url and not url:
            problems.append(f"{label}: 只有 file 没有 base_url/url，拼不出下载地址")
        if url and not url.lower().startswith(("http://", "https://")):
            problems.append(f"{label}: url 必须是 http(s)")

        key = (kind, name, version)
        if key in seen:
            problems.append(f"{label}: 重复条目（同 kind+name+version）")
        seen.add(key)

    return problems


def main() -> int:
    if len(sys.argv) < 2:
        print("用法：python scripts/check_runtime_index.py <index.json>")
        return 2

    path = sys.argv[1]
    try:
        with open(path, encoding="utf-8") as handle:
            index = json.load(handle)
    except FileNotFoundError:
        print(f"::error::找不到 {path}")
        return 1
    except json.JSONDecodeError as error:
        print(f"::error::不是合法 JSON：{error}")
        return 1

    problems = check(index)
    count = len(index.get("runtimes") or [])
    if problems:
        print(f"::error::index.json 不完整（{len(problems)} 处，共 {count} 条）：")
        for problem in problems:
            print(f"  - {problem}")
        return 1

    print(f"index.json 校验通过（{count} 条）")
    return 0


if __name__ == "__main__":
    sys.exit(main())
