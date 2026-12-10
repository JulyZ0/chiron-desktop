"""提交前编码体检：UTF-8 合法性、U+FFFD、BOM 规则。

规则（与仓库 commit-msg / 编码检查一致）：
  - 文本文件必须是合法 UTF-8
  - 不允许出现替换字符 U+FFFD（说明曾经编码转换错过）
  - 不允许 BOM，`.ps1` 例外（PowerShell 需要 BOM 才能正确读中文）
"""

import io
import os
import sys


# Windows CI 的 Python 默认 stdout 是 cp1252，中文 print 会直接
# UnicodeEncodeError 把脚本打成失败（本地 UTF-8 终端下看不出来）。
# 这里显式切到 UTF-8；workflow 里的 PYTHONUTF8=1 是第二道保险。
if hasattr(sys.stdout, "reconfigure"):
    sys.stdout.reconfigure(encoding="utf-8", errors="replace")
if hasattr(sys.stderr, "reconfigure"):
    sys.stderr.reconfigure(encoding="utf-8", errors="replace")
ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
SUFFIXES = {
    ".go", ".md", ".py", ".yml", ".yaml", ".json", ".ts", ".vue", ".nsi",
    ".ps1", ".txt", ".sql", ".toml", ".cfg", ".ini", ".js",
}
# BOM 只对这两类是**要求**（PowerShell / NSIS 读中文需要）；其余类型不允许有 BOM。
# 注意：本仓库工作区是 CRLF（Windows + autocrlf），**不检查行尾**——
# 那不是编码问题，检查它只会产生 500+ 条噪声。
BOM_ALLOWED = {".ps1", ".nsi"}
SKIP_DIRS = {
    ".git", "node_modules", "tmp", "dist", "logs", "bundled", "resources",
    "venv", ".venv", "__pycache__", "market", "assets", ".pytest_cache",
}

problems = []
checked = 0

for dirpath, dirnames, filenames in os.walk(ROOT):
    dirnames[:] = [d for d in dirnames if d not in SKIP_DIRS]
    for name in filenames:
        suffix = os.path.splitext(name)[1].lower()
        if suffix not in SUFFIXES:
            continue
        path = os.path.join(dirpath, name)
        rel = os.path.relpath(path, ROOT).replace("\\", "/")
        try:
            raw = io.open(path, "rb").read()
        except OSError as exc:
            problems.append((rel, f"读取失败：{exc}"))
            continue
        checked += 1
        try:
            text = raw.decode("utf-8")
        except UnicodeDecodeError as exc:
            problems.append((rel, f"非 UTF-8：{exc}"))
            continue
        if "\ufffd" in text:
            problems.append((rel, "含替换字符 U+FFFD（此前编码转换出错）"))
        if raw.startswith(b"\xef\xbb\xbf") and suffix not in BOM_ALLOWED:
            problems.append((rel, "有 BOM（该类型不允许）"))

print(f"检查文件数：{checked}")
if not problems:
    print("OK: 编码体检通过")
    sys.exit(0)

print(f"FAIL: {len(problems)} 个问题")
for rel, reason in problems:
    print(f"  {rel}: {reason}")
sys.exit(1)
