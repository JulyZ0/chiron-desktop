#!/usr/bin/env python3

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
ENV_EXAMPLE = ROOT / ".env.example"

REF = re.compile(r"\$\{([A-Za-z_][A-Za-z0-9_]*)([^}]*)\}")
ENTRY = re.compile(r"^[A-Za-z_][A-Za-z0-9_]*\s*=")


def compose_files() -> list[pathlib.Path]:
    found = []
    for pattern in ("docker-compose*.yml", "docker-compose*.yaml", "*/docker-compose*.yml",
                    "*/docker-compose*.yaml"):
        for p in ROOT.glob(pattern):
            if "node_modules" in p.parts or "vendor" in p.parts or ".git" in p.parts:
                continue
            if p not in found:
                found.append(p)
    return sorted(found)


def has_default(modifier: str) -> bool:
    return modifier.startswith(":-") or modifier.startswith("-")


def main() -> int:
    files = compose_files()
    if not files:
        print("守卫自身失效：没找到 docker-compose 文件")
        return 1

    required: dict[str, set[str]] = {}
    seen_refs = 0
    for p in files:
        for m in REF.finditer(p.read_text(encoding="utf-8", errors="replace")):
            seen_refs += 1
            if not has_default(m.group(2)):
                required.setdefault(m.group(1), set()).add(p.name)

    if not seen_refs:
        print("守卫自身失效：compose 里一条 `${VAR…}` 引用都没找到（判据已过期？）")
        return 1

    if not ENV_EXAMPLE.exists():
        print(f"守卫自身失效：找不到 {ENV_EXAMPLE}")
        return 1

    documented = set()
    for line in ENV_EXAMPLE.read_text(encoding="utf-8", errors="replace").splitlines():
        s = line.strip().lstrip("#").strip()
        if ENTRY.match(s):
            documented.add(s.split("=", 1)[0].strip())

    missing = sorted(set(required) - documented)
    if missing:
        print(f"compose 必填但 .env.example 没写：{len(missing)} 个")
        for name in missing:
            print(f"  [X] {name}  ← {', '.join(sorted(required[name]))}")
        print("\n修法：在 .env.example 的「compose 必填」区块补一行"
              "（可写成注释形态，与既有风格一致）")
        return 1

    if required:
        detail = f"（{'/'.join(sorted(required))}）"
    else:
        detail = "（当前 compose 全部变量都带默认值）"
    print(
        f"compose 必填变量全部有文档：{len(required)} 个{detail}；"
        f"共解析 {seen_refs} 处引用；.env.example 条目（含注释）{len(documented)} 个"
    )
    return 0


if __name__ == "__main__":
    sys.exit(main())
