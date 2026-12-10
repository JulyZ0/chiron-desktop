from __future__ import annotations

import json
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
REPO = Path(__file__).resolve().parent.parent
API = REPO / "internal" / "api"

HANDLE = re.compile(r'mux\.Handle\("(GET|POST|PUT|PATCH|DELETE)\s+(/v1/[^"]*)"')
PROXY_VARS = re.compile(r"\b(graphP|kbP|chatP|capP|memP|mediaP|pluginP|skillP|agentP|uploadP)\s*\(")


def scan_routes() -> list[dict]:
    rows: list[dict] = []
    for path in sorted(API.glob("routes_*.go")):
        if path.name.endswith("_test.go"):
            continue
        text = path.read_text(encoding="utf-8", errors="replace")
        for match in HANDLE.finditer(text):
            method, route = match.group(1), match.group(2)
            start = text.rfind("\n", 0, match.start()) + 1
            end = text.find("\n", match.start())
            line = text[start : end if end != -1 else len(text)]
            engine = bool(
                "pythonClient" in line or PROXY_VARS.search(line) or "ForwardRequest" in line
            )
            parts = route.split("/")
            rows.append(
                {
                    "file": path.name,
                    "method": method,
                    "path": route,
                    "group": parts[2] if len(parts) > 2 else "",
                    "engine": engine,
                }
            )
    return rows


def main() -> int:
    rows = scan_routes()
    total = len(rows)
    engine = [r for r in rows if r["engine"]]

    by_group: dict[str, dict[str, int]] = {}
    for r in rows:
        g = by_group.setdefault(r["group"], {"total": 0, "engine": 0})
        g["total"] += 1
        if r["engine"]:
            g["engine"] += 1

    report = {
        "total_routes": total,
        "engine_routes": len(engine),
        "native_routes": total - len(engine),
        "engine_ratio": round(len(engine) / total * 100, 1) if total else 0,
        "by_group": {
            k: {
                **v,
                "native": v["total"] - v["engine"],
                "engine_ratio": round(v["engine"] / v["total"] * 100, 1) if v["total"] else 0,
            }
            for k, v in sorted(by_group.items(), key=lambda kv: -kv[1]["total"])
        },
    }
    print(json.dumps(report, ensure_ascii=False, indent=2))
    return 0


if __name__ == "__main__":
    sys.exit(main())
