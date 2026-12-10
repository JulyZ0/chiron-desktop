from __future__ import annotations

import os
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
MAX_BLOCK = 6
SKIP_PREFIXES = ("vendor/", "node_modules/", "frontend-vue/dist/", "python-engine/data/")
SOURCE_SUFFIXES = {".go", ".py"}
COMMENT = re.compile(r"^\s*(//|#)")
DECOR = re.compile(r"^\s*(//|#)\s*[─━=\-—_*]{4,}\s*$")
WISH = re.compile(r"\b(TODO|FIXME|XXX|HACK)\b\s*[:(]")
OWNED_WISH = re.compile(r"\b(TODO|FIXME|XXX|HACK)\b[^\n]*?(\(@|#[0-9]+|https?://)")


def _git(*args: str) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        ["git", *args], cwd=REPO, capture_output=True, text=True,
        encoding="utf-8", errors="replace",
    )


def base_of(argv: list[str]) -> str:
    for i, a in enumerate(argv):
        if a == "--base" and i + 1 < len(argv):
            return argv[i + 1]
        if a.startswith("--base="):
            return a.split("=", 1)[1]
    env = os.environ.get("COMMENT_HYGIENE_BASE", "").strip()
    if env.strip("0"):
        return env
    for cand in ("origin/main", "origin/master", "HEAD~1"):
        if _git("rev-parse", "--verify", "--quiet", cand).returncode == 0:
            return cand
    return ""


def merge_base(base: str) -> str | None:
    r = _git("merge-base", base, "HEAD")
    if r.returncode != 0:
        return None
    return (r.stdout or "").strip() or None


def changed_added_lines(base: str) -> dict[str, set[int]] | None:
    anchor = merge_base(base) or base
    r = _git("diff", "--unified=0", "--no-color", anchor)
    if r.returncode != 0:
        return None
    out = r.stdout or ""
    files: dict[str, set[int]] = {}
    cur = ""
    for line in out.splitlines():
        if line.startswith("+++ b/"):
            cur = line[6:].strip()
            continue
        m = re.search(r"^@@ [^+]*\+(\d+)(?:,(\d+))?", line)
        if not cur or not m:
            continue
        start, count = int(m.group(1)), int(m.group(2) or 1)
        files.setdefault(cur, set()).update(range(start, start + count))
    return files


def is_source(path: str) -> bool:
    return pathlib.Path(path).suffix in SOURCE_SUFFIXES and not path.startswith(SKIP_PREFIXES)


def untracked_sources() -> set[str]:
    r = _git("ls-files", "--others", "--exclude-standard")
    if r.returncode != 0:
        return set()
    return {p for p in (r.stdout or "").splitlines() if is_source(p)}


def scan(path: str, added: set[int]) -> tuple[list[str], list[str]]:
    try:
        body = (REPO / path).read_text(encoding="utf-8").splitlines()
    except (UnicodeDecodeError, OSError):
        return [], []
    errors: list[str] = []
    warns: list[str] = []
    block: list[tuple[int, str]] = []

    def flush() -> None:
        if len(block) >= MAX_BLOCK and any(n in added for n, _ in block):
            first_no, first_raw = block[0]
            if len(first_raw) - len(first_raw.lstrip()) > 0:
                warns.append(
                    f"{path}:{first_no}-{block[-1][0]} 函数体内连续注释 {len(block)} 行"
                    " —— 讲设计取舍/背景推导的应移入 docs/"
                )
        block.clear()

    for no, raw in enumerate(body, start=1):
        if not COMMENT.match(raw):
            flush()
            continue
        if no in added:
            if DECOR.match(raw):
                errors.append(f"{path}:{no} 分隔装饰线：{raw.strip()[:60]}")
            el = WISH.search(raw)
            if el and not OWNED_WISH.search(raw):
                errors.append(f"{path}:{no} 无主 {el.group(1)}：{raw.strip()[:70]}")
        block.append((no, raw))
    flush()
    return errors, warns


def main() -> int:
    base = base_of(sys.argv)
    if not base:
        print("FAIL: 找不到可比基线（用 --base 或 COMMENT_HYGIENE_BASE 指定）")
        return 1
    added = changed_added_lines(base)
    if added is None:
        for cand in ("origin/master", "origin/main", "HEAD~1"):
            if _git("rev-parse", "--verify", "--quiet", cand).returncode != 0:
                continue
            added = changed_added_lines(cand)
            if added is not None:
                print(f"note: 基线 {base} 不可达，回退到 {cand}")
                base = cand
                break
    if added is None:
        print(f"FAIL: 无法对比基线 {base}（git diff 失败）；CI 里需 fetch-depth: 0")
        return 1
    targets = sorted(
        p for p in added
        if is_source(p)
    )
    fresh = untracked_sources()
    for p in fresh:
        try:
            total = len((REPO / p).read_text(encoding="utf-8").splitlines())
        except (UnicodeDecodeError, OSError):
            continue
        added[p] = set(range(1, total + 1))
    targets = sorted(set(targets) | fresh)
    errors: list[str] = []
    warns: list[str] = []
    for p in targets:
        e, w = scan(p, added[p])
        errors += e
        warns += w

    print(f"注释卫生（对比 {base}）：检查 {len(targets)} 个改动的源码文件")
    for line in errors:
        print(f"  error {line}")
    for line in warns:
        print(f"  warn  {line}")
    if not errors and not warns:
        print("OK: 无新增注释问题")
        return 0
    print(f"\n{len(errors)} 条 error、{len(warns)} 条 warn。"
          "error 在 --strict 下失败；warn 仅提示。")
    return 1 if (errors and "--strict" in sys.argv) else 0


if __name__ == "__main__":
    sys.exit(main())
