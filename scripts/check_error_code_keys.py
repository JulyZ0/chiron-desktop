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
ROOT = pathlib.Path(__file__).resolve().parents[1]
GO_FILE = ROOT / "internal" / "api" / "error_codes.go"
LANGS = ("zh-CN", "en-US", "ar")

FRONTEND_ONLY = ("timeout", "network_error", "payload_too_large", "http_status")

_TS_KEY = re.compile(r"(?m)^  ([a-z][a-z0-9_]*)\s*:")


def go_codes() -> list[str]:
    text = GO_FILE.read_text(encoding="utf-8")
    return sorted(set(re.findall(r'(?m)^\s*Code[A-Za-z0-9_]*\s*=\s*"([a-z0-9_]+)"', text)))


def ts_keys(lang: str) -> set[str]:
    path = ROOT / "frontend-vue" / "src" / "locales" / lang / "errors.ts"
    if not path.exists():
        return set()
    return set(_TS_KEY.findall(path.read_text(encoding="utf-8")))


def main() -> int:
    if not GO_FILE.exists():
        print(f"FAIL: 找不到 {GO_FILE}", file=sys.stderr)
        return 1

    codes = go_codes()
    if not codes:
        print("FAIL: 从 error_codes.go 解析不到任何 Code* 常量（写法变了？）", file=sys.stderr)
        return 1

    locales = {lang: ts_keys(lang) for lang in LANGS}
    required = set(codes) | set(FRONTEND_ONLY)

    problems: list[str] = []
    for lang, keys in locales.items():
        if not keys:
            problems.append(f"{lang}: 解析不到任何键（文件缺失或写法变了？）")
            continue
        missing = sorted(required - keys)
        if missing:
            problems.append(f"{lang}: 缺契约键 {missing}")

    present = {lang: keys for lang, keys in locales.items() if keys}
    if len(present) == len(LANGS):
        base_lang = LANGS[0]
        for lang in LANGS[1:]:
            only_here = sorted(present[lang] - present[base_lang])
            only_base = sorted(present[base_lang] - present[lang])
            if only_here or only_base:
                problems.append(
                    f"三语言键集不一致：只在 {lang} {only_here or '—'}；"
                    f"只在 {base_lang} {only_base or '—'}"
                )

    if problems:
        print("FAIL: 错误码键集漂移（internal/api/error_codes.go 的硬要求）：", file=sys.stderr)
        for p in problems:
            print("  - " + p, file=sys.stderr)
        print(
            "\n补法见 internal/api/error_codes.go「新增 / 修改错误码的清单」：先写 zh-CN，再补 en-US / ar。",
            file=sys.stderr,
        )
        return 1

    print(
        f"OK: 错误码键集一致 —— Go Code* {len(codes)} 个 + 前端专用 {len(FRONTEND_ONLY)} 个"
        f" 在 {'/'.join(LANGS)} 三语言中都存在，且三语言键集完全相同"
        f"（各 {len(present[LANGS[0]])} 键）。"
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
