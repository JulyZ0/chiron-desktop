"""静态提取 Python 工具注册表，产出 Go 迁移的对照基线。

为什么是静态提取：`/v1/tools` 的输出依赖运行时（技能会动态注册工具），
而当前没有可用的引擎环境。用 AST 扫 `registry.register(...)`，
能拿到**代码里写死的**那部分工具名、描述与参数 schema——正是 Go 侧
第一批要落地的清单。

注册调用是关键字形式：

    registry.register(
        name="read_archive",
        description=(...),
        parameters={...},
        handler=...,
    )

其中 name 有时是模块级常量（如 `ASK_USER_TOOL`），所以先收集同文件内的
字符串常量再解析。

输出：`internal/tools/testdata/python_tools.json`

用法：
    python scripts/dump_python_tools.py
    python scripts/dump_python_tools.py --out /tmp/tools.json
"""

from __future__ import annotations

import argparse
import ast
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
TOOLS_DIR = ROOT / "python-engine" / "app" / "tools"
OUT_DEFAULT = ROOT / "internal" / "tools" / "testdata" / "python_tools.json"


def literal(node: ast.AST | None) -> object | None:
    if node is None:
        return None
    try:
        return ast.literal_eval(node)
    except (ValueError, SyntaxError):
        return None


def module_constants(tree: ast.Module) -> dict[str, str]:
    """收集模块级字符串常量（`NAME = "value"`）。"""
    consts: dict[str, str] = {}
    for node in tree.body:
        if not isinstance(node, ast.Assign) or len(node.targets) != 1:
            continue
        target = node.targets[0]
        if not isinstance(target, ast.Name):
            continue
        value = literal(node.value)
        if isinstance(value, str):
            consts[target.id] = value
    return consts


def resolve(node: ast.AST | None, consts: dict[str, str]) -> str | None:
    """把字面量或同文件常量解析成字符串。"""
    if node is None:
        return None
    value = literal(node)
    if isinstance(value, str):
        return value
    if isinstance(node, ast.Name):
        return consts.get(node.id)
    return None


def extract_from(path: Path) -> tuple[list[dict], list[dict]]:
    source = io.open(path, encoding="utf-8").read()
    tree = ast.parse(source)
    consts = module_constants(tree)
    found: list[dict] = []
    unresolved: list[dict] = []

    for node in ast.walk(tree):
        if not isinstance(node, ast.Call):
            continue
        func = node.func
        callee = getattr(func, "attr", None) or getattr(func, "id", None)
        if callee != "register":
            continue

        kwargs = {kw.arg: kw.value for kw in node.keywords if kw.arg}
        positional = list(node.args)

        # name：优先关键字，其次第一个位置参数
        name_node = kwargs.get("name") or (positional[0] if positional else None)
        tool_name = resolve(name_node, consts)
        if not tool_name:
            unresolved.append({"file": path.name, "line": node.lineno,
                               "reason": "工具名无法静态解析"})
            continue

        description_node = kwargs.get("description") or (positional[1] if len(positional) > 1 else None)
        description = resolve(description_node, consts) or ""

        parameters = None
        for key in ("parameters", "schema", "input_schema"):
            if key in kwargs:
                parameters = literal(kwargs[key])
                break

        found.append({
            "name": tool_name,
            "description": description,
            "parameters": parameters,
            "file": path.name,
            "line": node.lineno,
        })
    return found, unresolved


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="静态提取 Python 工具注册表")
    parser.add_argument("--out", default=str(OUT_DEFAULT))
    args = parser.parse_args(argv)

    if not TOOLS_DIR.is_dir():
        print(f"找不到工具目录：{TOOLS_DIR}", file=sys.stderr)
        return 2

    tools: list[dict] = []
    unresolved: list[dict] = []
    for path in sorted(TOOLS_DIR.glob("*.py")):
        found, missed = extract_from(path)
        tools.extend(found)
        unresolved.extend(missed)

    tools.sort(key=lambda item: item["name"])
    payload = {
        "generatedFrom": "python-engine/app/tools/*.py（AST 静态提取）",
        "count": len(tools),
        "withParameters": sum(1 for t in tools if t.get("parameters")),
        "tools": tools,
        "unresolvedCount": len(unresolved),
        "unresolved": unresolved,
    }
    out = Path(args.out)
    out.parent.mkdir(parents=True, exist_ok=True)
    io.open(out, "w", encoding="utf-8", newline="\n").write(
        json.dumps(payload, ensure_ascii=False, indent=2) + "\n")
    print(f"{out.relative_to(ROOT)}：{len(tools)} 个工具（{payload['withParameters']} 个带 schema），"
          f"{len(unresolved)} 处未能静态解析")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
