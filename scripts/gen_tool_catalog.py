"""把 AST 提取的 Python 工具基线转成 Go 侧可用的内置工具目录。

输入：`internal/tools/testdata/python_tools.json`（由 dump_python_tools.py 生成）
输出：`internal/tools/catalog.json`（Go 侧 embed 的数据，纯数据、无逻辑）

为什么产出 JSON 而不是 .go 字面量：工具描述里有大量 CJK 与引号，
拼成 Go 源码要么用反引号（里面不能有反引号）要么逐处转义，
一次写错就是编译错误或描述被截断。embed 一个 JSON 文件既安全
又便于人工 diff（字段顺序稳定）。

`source` 字段：本目录只收录 `app/tools/*.py` 里注册的工具，全部标记为
`builtin`。deployment（用户部署的扩展）与 skill（技能池）来自运行时，
由各自的模块在 P7-2 后续阶段补齐——那时 `/v1/tools` 才具备与 Python
完全等价的合并能力。

用法：
    python scripts/gen_tool_catalog.py
"""

from __future__ import annotations

import argparse
import io
import json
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
BASELINE = ROOT / "internal" / "tools" / "testdata" / "python_tools.json"
OUT_DEFAULT = ROOT / "internal" / "tools" / "catalog.json"

# 这些工具按需求移除（浏览器改扩展实现、语音工具删除），
# 不进 Go 目录。留在这里显式列出，避免"以为漏了"。
DROPPED = {
    "browser_navigate", "browser_click", "browser_type", "browser_screenshot",
    "browser_extract", "browser_eval", "browser_wait", "computer_use",
}


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="生成 Go 侧内置工具目录")
    parser.add_argument("--baseline", default=str(BASELINE))
    parser.add_argument("--out", default=str(OUT_DEFAULT))
    args = parser.parse_args(argv)

    baseline_path = Path(args.baseline)
    if not baseline_path.is_file():
        print(f"缺少基线：{baseline_path}（先跑 scripts/dump_python_tools.py）", file=sys.stderr)
        return 2

    baseline = json.loads(io.open(baseline_path, encoding="utf-8").read())
    tools = []
    dropped = []
    for item in baseline.get("tools", []):
        name = item.get("name") or ""
        if not name:
            continue
        if name in DROPPED:
            dropped.append(name)
            continue
        parameters = item.get("parameters")
        if parameters is None:
            # 没有 schema 的工具在 Python 侧是 `parameters=None`；
            # OpenAI 约定用空对象，这里统一成 {"type":"object","properties":{}}，
            # 由 catalog.go 的校验保证「要么是合法 JSON，要么是 null」。
            parameters = {"type": "object", "properties": {}}
        tools.append({
            "name": name,
            "description": item.get("description") or "",
            "parameters": parameters,
            "source": "builtin",
        })

    tools.sort(key=lambda item: item["name"])
    payload = {
        "generatedFrom": "internal/tools/testdata/python_tools.json",
        "count": len(tools),
        "tools": tools,
    }
    out = Path(args.out)
    out.parent.mkdir(parents=True, exist_ok=True)
    io.open(out, "w", encoding="utf-8", newline="\n").write(
        json.dumps(payload, ensure_ascii=False, indent=2) + "\n")
    print(f"{out.relative_to(ROOT)}：{len(tools)} 个内置工具"
          + (f"（按需求剔除 {len(dropped)} 个：{', '.join(dropped)}）" if dropped else ""))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
