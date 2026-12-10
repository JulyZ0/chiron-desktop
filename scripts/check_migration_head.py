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
DEFAULT_DIR = pathlib.Path("migrations/versions")
REVISION_RE = re.compile(r"^revision\s*(?::[^=\n]+)?=\s*[\"']([^\"']+)[\"']", re.M)
DOWN_RE = re.compile(r"^down_revision\s*(?::[^=\n]+)?=\s*(.+)$", re.M)
QUOTED_RE = re.compile(r"[\"']([^\"']+)[\"']")


def parse(target: pathlib.Path) -> tuple[dict[str, str], set[str]]:
    revisions: dict[str, str] = {}
    parents: set[str] = set()
    for f in sorted(target.glob("*.py")):
        text = f.read_text(encoding="utf-8")
        m = REVISION_RE.search(text)
        if not m:
            raise ValueError(f"{f.name}: 找不到 revision 声明")
        revisions[m.group(1)] = f.name
        d = DOWN_RE.search(text)
        if d:
            parents.update(QUOTED_RE.findall(d.group(1)))
    return revisions, parents


def main(argv: list[str]) -> int:
    target = pathlib.Path(argv[1]) if len(argv) > 1 else DEFAULT_DIR
    if not target.is_dir():
        print(f"   ✘ 找不到迁移目录：{target}", file=sys.stderr)
        return 1
    try:
        revisions, parents = parse(target)
    except (OSError, UnicodeDecodeError, ValueError) as exc:
        print(f"   ✘ {exc}", file=sys.stderr)
        return 1
    if not revisions:
        print(f"   ✘ {target} 里没有任何带 revision 的迁移文件", file=sys.stderr)
        return 1
    heads = sorted(set(revisions) - parents)
    print(f"   revisions={len(revisions)} heads={heads}")
    if len(heads) != 1:
        print("   ✘ 迁移链必须只有 1 个 head（分叉会让网关拒绝启动）", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
