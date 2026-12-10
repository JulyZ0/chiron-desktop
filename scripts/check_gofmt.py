"""gofmt 检查（按 git 存储内容，而不是工作区行尾）。

为什么需要它：仓库用 `core.autocrlf`，Windows 工作区里的 `.go` 是 CRLF，
而 `gofmt` 期望 LF —— 直接 `gofmt -l internal cmd` 会把**每个** `.go` 文件都列为
"需要格式化"，产生假红灯（实测 3 个文件的内容在 git 里本来是干净的）。

做法：把 git 里的 blob（LF）导出到临时目录再校验，结论只反映真实格式问题。
CI 也跑这个脚本，所以本地与 CI 结论一致。

用法：
    python scripts/check_gofmt.py            # 全量
    python scripts/check_gofmt.py --fix      # 在工作区就地格式化（会把 CRLF 改成 LF）
"""

from __future__ import annotations

import os
import subprocess
import sys
import tempfile


# Windows CI 的 Python 默认 stdout 是 cp1252，中文 print 会直接
# UnicodeEncodeError 把脚本打成失败（本地 UTF-8 终端下看不出来）。
# 这里显式切到 UTF-8；workflow 里的 PYTHONUTF8=1 是第二道保险。
if hasattr(sys.stdout, "reconfigure"):
    sys.stdout.reconfigure(encoding="utf-8", errors="replace")
if hasattr(sys.stderr, "reconfigure"):
    sys.stderr.reconfigure(encoding="utf-8", errors="replace")
ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))


def go_files() -> list[str]:
    """列出 git 跟踪的 .go 文件（相对仓库根、正斜杠）。"""
    out = subprocess.run(
        ["git", "ls-files", "*.go"],
        cwd=ROOT, capture_output=True, text=True, encoding="utf-8", check=True,
    ).stdout
    return [line.strip() for line in out.splitlines() if line.strip()]


def main(argv: list[str] | None = None) -> int:
    args = argv if argv is not None else sys.argv[1:]

    if "--fix" in args:
        files = go_files()
        if not files:
            print("没有 .go 文件")
            return 0
        result = subprocess.run(["gofmt", "-w"] + files, cwd=ROOT,
                                capture_output=True, text=True)
        print(result.stdout or "gofmt -w 完成")
        if result.returncode != 0:
            print(result.stderr, file=sys.stderr)
        return result.returncode

    files = go_files()
    if not files:
        print("没有 .go 文件")
        return 0

    unformatted: list[str] = []
    with tempfile.TemporaryDirectory() as tmp:
        for index, rel in enumerate(files):
            blob = subprocess.run(
                ["git", "show", f"HEAD:{rel}"],
                cwd=ROOT, capture_output=True,
            )
            if blob.returncode != 0:
                # 新文件还没进 HEAD：用工作区内容。
                blob = subprocess.run(
                    ["git", "hash-object", "-w", "--stdin"],
                    cwd=ROOT, capture_output=True, input=b"",
                )
                try:
                    with open(os.path.join(ROOT, rel), "rb") as handle:
                        raw = handle.read()
                except OSError:
                    continue
            else:
                raw = blob.stdout
            probe = os.path.join(tmp, f"probe{index}.go")
            with open(probe, "wb") as handle:
                handle.write(raw)
            listed = subprocess.run(["gofmt", "-l", probe],
                                    capture_output=True, text=True)
            if listed.stdout.strip():
                unformatted.append(rel)

    if unformatted:
        print(f"FAIL: {len(unformatted)} 个 .go 文件需要 gofmt（按 git 存储内容判断）：")
        for rel in unformatted:
            print(f"  {rel}")
        print("\n修：python scripts/check_gofmt.py --fix")
        return 1

    print(f"OK: {len(files)} 个 .go 文件格式正确（LF blob 校验）")
    return 0


if __name__ == "__main__":
    sys.exit(main())
