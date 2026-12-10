"""把 alembic 迁移链导出成静态 SQL，供 Go 侧运行期直接执行。

为什么需要它：P7 之后本地栈由 Go 拉起，PG 就绪后要建表，
但 `alembic upgrade head` 需要 Python 解释器与 alembic 包——
那是我们要去掉的东西。

做法：**构建期**逐个 revision 生成 SQL（alembic 的离线模式，
不需要连数据库），运行期由 `internal/shell/stack/migrations.go`
按 `alembic_version` 增量执行。产物入库（`migrations/sql/`），
随安装包一起分发。

用法：
    python scripts/gen_migration_sql.py
    # 或指定输出目录
    python scripts/gen_migration_sql.py --out migrations/sql
"""

from __future__ import annotations

import argparse
import io
import os
import re
import subprocess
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
VERSIONS = ROOT / "migrations" / "versions"
OUT_DEFAULT = ROOT / "migrations" / "sql"
REVISION_RE = re.compile(r'^revision:\s*str\s*=\s*"([^"]+)"', re.M)
DOWN_REVISION_RE = re.compile(r'^down_revision:.*?=\s*"([^"]+)"', re.M)
HEAD_FILENAME = "head.txt"


def list_revisions() -> list[tuple[str, str]]:
    """返回 [(revision, down_revision)]，按 revision 排序。"""
    rows: list[tuple[str, str]] = []
    for path in sorted(VERSIONS.glob("*.py")):
        text = io.open(path, encoding="utf-8").read()
        rev = REVISION_RE.search(text)
        if not rev:
            continue
        down = DOWN_REVISION_RE.search(text)
        rows.append((rev.group(1), down.group(1) if down else ""))
    return rows


def db_url() -> str:
    """离线生成也需要一个 dialect；给一个不会被真正连接的地址即可。"""
    for key in ("DATABASE_DSN", "POSTGRES_DSN"):
        value = (os.environ.get(key) or "").strip()
        if value:
            return value
    return "postgresql://postgres@127.0.0.1:5432/chiron"


def generate(from_rev: str, to_rev: str) -> str:
    """调用 alembic 生成 from_rev:to_rev 的 SQL（只取 stdout）。"""
    env = dict(os.environ)
    env["PYTHONIOENCODING"] = "utf-8"
    env.setdefault("DATABASE_DSN", db_url())
    args = [sys.executable, "-m", "alembic", "-c", "alembic.ini", "upgrade", f"{from_rev}:{to_rev}", "--sql"]
    proc = subprocess.run(args, cwd=str(ROOT), env=env, capture_output=True, text=True, encoding="utf-8")
    if proc.returncode != 0:
        raise SystemExit(f"alembic 生成 {from_rev}:{to_rev} 失败：\n{proc.stderr[-2000:]}")
    return strip_leading_noise(proc.stdout)


def strip_leading_noise(sql: str) -> str:
    """去掉 env.py 打在 stdout 的引导行，只留从 `BEGIN;` 开始的部分。"""
    marker = "BEGIN;"
    idx = sql.find(marker)
    if idx < 0:
        return sql
    return sql[idx:]


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="导出迁移链为静态 SQL")
    parser.add_argument("--out", default=str(OUT_DEFAULT), help="输出目录")
    args = parser.parse_args(argv)

    out_dir = Path(args.out)
    out_dir.mkdir(parents=True, exist_ok=True)

    revisions = list_revisions()
    if not revisions:
        print("没有找到任何 revision", file=sys.stderr)
        return 2

    ordered = sorted(revisions)
    previous = ""
    for rev, down in ordered:
        if down and previous and down != previous:
            print(f"警告：{rev} 的 down_revision={down} 与上一条 {previous} 不一致（迁移链可能分叉）",
                  file=sys.stderr)
        sql = generate(down or "base", rev)
        target = out_dir / f"{rev}.sql"
        io.open(target, "w", encoding="utf-8", newline="\n").write(sql)
        print(f"{target.relative_to(ROOT)}  ({len(sql.splitlines())} 行)")
        previous = rev

    head = ordered[-1][0]
    io.open(out_dir / HEAD_FILENAME, "w", encoding="utf-8", newline="\n").write(head + "\n")
    print(f"head = {head}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
